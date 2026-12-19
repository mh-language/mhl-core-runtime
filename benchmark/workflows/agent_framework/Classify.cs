// Classifica uma frase do MASSIVE com o Microsoft Agent Framework: domínio e intenção em paralelo.
// O grafo é o mesmo dos outros motores. Cada passo é um executor, e o framework grava um checkpoint
// em disco (FileSystemJsonCheckpointStore) ao fim de cada superstep. Como em classify_langgraph.py,
// o passo chama o modelo com o cliente HTTP da plataforma, sem um ChatClient por cima.
using System.Net.Http.Json;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using Microsoft.Agents.AI.Workflows;
using Microsoft.Agents.AI.Workflows.Checkpointing;

public record Prompts(
    [property: JsonPropertyName("scenario_prompt")] string Scenario,
    [property: JsonPropertyName("intent_prompt")] string Intent);

public record Label(string Task, string Value);

public record Classification(
    [property: JsonPropertyName("scenario")] string Scenario,
    [property: JsonPropertyName("intent")] string Intent);

public sealed class InjectedFailure() : Exception("injected benchmark failure");

public static class Gateway
{
    static readonly HttpClient Http = new() { Timeout = TimeSpan.FromSeconds(60) };
    static readonly string Url = Environment.GetEnvironmentVariable("BENCH_GATEWAY")!;
    static readonly string Model = Environment.GetEnvironmentVariable("BENCH_MODEL")!;
    public static readonly string Fault = Environment.GetEnvironmentVariable("BENCH_FAULT") ?? "none";

    public static async Task<JsonNode> PostAsync(string path, JsonNode body, CancellationToken stop)
    {
        // StringContent: o corpo vai com Content-Length (o JsonContent iria em chunks, que o gateway não lê).
        using StringContent json = new(body.ToJsonString(), Encoding.UTF8, "application/json");
        using HttpResponseMessage response = await Http.PostAsync(Url + path, json, stop);
        response.EnsureSuccessStatusCode();
        return (await response.Content.ReadFromJsonAsync(BenchJson.Default.JsonNode, stop))!;
    }

    public static async Task<string> GenerateAsync(string prompt, CancellationToken stop)
    {
        JsonObject body = new() { ["contents"] = new JsonArray(new JsonObject { ["role"] = "user", ["parts"] = new JsonArray(new JsonObject { ["text"] = prompt }) }) };
        JsonNode reply = await PostAsync($"/v1beta/models/{Model}:generateContent", body, stop);
        JsonArray parts = reply["candidates"]![0]!["content"]!["parts"]!.AsArray();
        return string.Concat(parts.Where(part => part!["thought"] is null).Select(part => (string)part!["text"]!));
    }

    public static async Task<string> ClassifyAsync(string prompt, CancellationToken stop) =>
        (string)JsonNode.Parse(await GenerateAsync(prompt, stop))!["label"]!;
}

// O WorkflowBuilder exige um executor inicial único: este só repassa a entrada aos dois ramos.
sealed class Start() : Executor<Prompts, Prompts>("start")
{
    public override ValueTask<Prompts> HandleAsync(Prompts input, IWorkflowContext context, CancellationToken stop = default) => new(input);
}

sealed class Domain() : Executor<Prompts, Label>("domain")
{
    public override async ValueTask<Label> HandleAsync(Prompts input, IWorkflowContext context, CancellationToken stop = default) =>
        new("scenario", await Gateway.ClassifyAsync(input.Scenario, stop));
}

sealed class Intent() : Executor<Prompts, Label>("intent")
{
    public override async ValueTask<Label> HandleAsync(Prompts input, IWorkflowContext context, CancellationToken stop = default)
    {
        // Falha injetada: espera a chamada de domínio terminar e falha antes de chamar o modelo.
        // Com "kill", o gateway mata o processo durante essa espera (uma queda no meio do grupo).
        if (Gateway.Fault is "intent" or "kill")
        {
            await Gateway.PostAsync("/fault", new JsonObject(), stop);
            throw new InjectedFailure();
        }
        return new("intent", await Gateway.ClassifyAsync(input.Intent, stop));
    }
}

// A junção: os dois ramos terminam no mesmo superstep, e os dois rótulos chegam no seguinte, um por chamada.
[YieldsOutput(typeof(Classification))]
sealed class Done() : Executor<Label>("done")
{
    readonly Dictionary<string, string> labels = [];

    public override async ValueTask HandleAsync(Label label, IWorkflowContext context, CancellationToken stop = default)
    {
        // Falha injetada: as duas classificações já terminaram.
        if (Gateway.Fault == "done")
        {
            throw new InjectedFailure();
        }
        labels[label.Task] = label.Value;
        if (labels.Count == 2)
        {
            await context.YieldOutputAsync(new Classification(labels["scenario"], labels["intent"]), stop);
        }
    }
}

public static class Classify
{
    // Um workflow novo por execução, como a documentação recomenda para executores com estado.
    static Workflow Build()
    {
        Start start = new();
        Domain domain = new();
        Intent intent = new();
        Done done = new();
        return new WorkflowBuilder(start)
            .AddFanOutEdge(start, [domain, intent])
            // Arestas diretas, não AddFanInBarrierEdge: na 1.29.0, um checkpoint gravado logo depois da
            // barreira não retoma (a mensagem volta embrulhada duas vezes em PortableValue) e o
            // NativeAOT não o serializa. O efeito é o mesmo: done só conclui com os dois rótulos.
            .AddEdge(domain, done)
            .AddEdge(intent, done)
            .WithOutputFrom(done)
            .Build();
    }

    public static Task<Result> RunAsync(Prompts? prompts, string state) => Runner.RunAsync(Build(), prompts, state);
}

public record Result(object? Output, List<string> Executed, string? Error);

public static class Runner
{
    const string Session = "benchmark";

    /// <summary>Roda o workflow, ou o retoma do último checkpoint de <paramref name="state"/> quando não há entrada.</summary>
    public static async Task<Result> RunAsync<TInput>(Workflow workflow, TInput? input, string state) where TInput : class
    {
        using FileSystemJsonCheckpointStore store = new(new DirectoryInfo(state));
        CheckpointManager checkpoints = CheckpointManager.CreateJson(store, BenchJson.Default.Options);
        await using StreamingRun run = input is null
            ? await InProcessExecution.ResumeStreamingAsync(workflow, (await checkpoints.GetLatestCheckpointAsync(Session))!, checkpoints)
            : await InProcessExecution.RunStreamingAsync(workflow, input, checkpoints, Session);
        object? output = null;
        string? error = null;
        List<string> executed = [];
        await foreach (WorkflowEvent evt in run.WatchStreamAsync())
        {
            switch (evt)
            {
                case ExecutorCompletedEvent completed when !executed.Contains(completed.ExecutorId):
                    executed.Add(completed.ExecutorId);
                    break;
                case WorkflowOutputEvent yielded:
                    output = yielded.Data;
                    break;
                case WorkflowErrorEvent failed:
                    error ??= failed.Exception?.GetBaseException().Message ?? "workflow error";
                    break;
            }
        }
        return new(output, executed, error ?? (output is null ? "the workflow ended without an output" : null));
    }
}

[JsonSerializable(typeof(Prompts))]
[JsonSerializable(typeof(Label))]
[JsonSerializable(typeof(Classification))]
[JsonSerializable(typeof(Trail))]
[JsonSerializable(typeof(JsonNode))]
[JsonSerializable(typeof(JsonObject))]
public sealed partial class BenchJson : JsonSerializerContext;
