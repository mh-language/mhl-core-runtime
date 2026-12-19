// Cadeia de K passos sequenciais no Microsoft Agent Framework, para medir o custo de cada passo.
// kind "plain": o passo só acrescenta um valor. kind "agent": o passo chama o modelo. O estado segue
// na mensagem de um executor para o próximo, e cada passo é um superstep, com um checkpoint no fim.
using System.Text.Json.Serialization;
using Microsoft.Agents.AI.Workflows;

public record Trail([property: JsonPropertyName("topic")] string Topic, [property: JsonPropertyName("trail")] string[] Items);

sealed class Step(int index, bool agent) : Executor<Trail, Trail>($"s{index}")
{
    public override async ValueTask<Trail> HandleAsync(Trail input, IWorkflowContext context, CancellationToken stop = default)
    {
        string value = agent ? await Gateway.GenerateAsync($"passo {index}: {input.Topic}", stop) : index.ToString();
        return input with { Items = [.. input.Items, value] };
    }
}

public static class Chain
{
    public static Task<Result> RunAsync(int steps, string kind, string topic, string state)
    {
        Step[] chain = [.. Enumerable.Range(1, steps).Select(index => new Step(index, kind == "agent"))];
        WorkflowBuilder builder = new(chain[0]);
        for (int i = 1; i < steps; i++)
        {
            builder.AddEdge(chain[i - 1], chain[i]);
        }
        return Runner.RunAsync(builder.WithOutputFrom(chain[^1]).Build(), new Trail(topic, []), state);
    }
}
