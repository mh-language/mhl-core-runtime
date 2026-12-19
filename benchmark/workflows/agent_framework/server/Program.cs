// O workflow de Classify.cs servido como ferramenta MCP: o par do `mhl serve mcp --http` na suíte
// concurrency. Usa o SDK oficial do MCP para C# (Streamable HTTP, sem estado entre requisições) no
// Kestrel, um processo só, com as threads do runtime usando todas as CPUs dos orquestradores.
//
// O FileSystemJsonCheckpointStore é exclusivo (um índice aberto por diretório) e não aceita uso
// concorrente: cada requisição grava num diretório próprio e o apaga no fim, como o `mhl serve` faz.
//
// Uso: bench-agent-framework-mcp --port <P>
using System.ComponentModel;
using ModelContextProtocol.Server;

WebApplicationBuilder builder = WebApplication.CreateSlimBuilder(args);
builder.Logging.SetMinimumLevel(LogLevel.Warning);
builder.Services.AddMcpServer().WithHttpTransport(options => options.Stateless = true).WithTools<ClassifyTool>(BenchJson.Default.Options);
WebApplication app = builder.Build();
app.MapGet("/readyz", () => "ok");
app.MapMcp("/mcp");
app.Run($"http://127.0.0.1:{app.Configuration["port"]}");

[McpServerToolType]
public sealed class ClassifyTool
{
    static readonly string Root = Path.Combine(Path.GetTempPath(), $"bench-agent-framework-{Environment.ProcessId}");

    [McpServerTool(Name = "Classify", UseStructuredContent = true), Description("Classifica o domínio e a intenção de uma frase.")]
    public static async Task<Classification> ClassifyAsync(string scenario_prompt, string intent_prompt)
    {
        string state = Path.Combine(Root, Guid.NewGuid().ToString("N"));
        try
        {
            Result result = await Classify.RunAsync(new Prompts(scenario_prompt, intent_prompt), state);
            return result.Error is null ? (Classification)result.Output! : throw new InvalidOperationException(result.Error);
        }
        finally
        {
            Directory.Delete(state, recursive: true);
        }
    }
}
