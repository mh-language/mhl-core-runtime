// Uma execução por processo:
//   bench-agent-framework classify '<inputs json>' [--resume]
//   bench-agent-framework chain <K> <plain|agent> '<inputs json>'
// Imprime {"ok", "executed", "vars"} como os outros motores; sai com 1 quando o workflow falha.
using System.Text.Json;
using System.Text.Json.Nodes;

Result result = args[0] == "classify"
    ? await Classify.RunAsync(args.Contains("--resume") ? null : JsonSerializer.Deserialize(args[1], BenchJson.Default.Prompts), "state")
    : await Chain.RunAsync(int.Parse(args[1]), args[2], (string)JsonNode.Parse(args[3])!["topic"]!, "state");

JsonObject report = new()
{
    ["ok"] = result.Error is null,
    ["executed"] = new JsonArray([.. result.Executed.Select(id => (JsonNode)id)]),
};
if (result.Error is null)
{
    report["vars"] = JsonSerializer.SerializeToNode(result.Output, result.Output!.GetType(), BenchJson.Default);
}
else
{
    report["error"] = result.Error;
}
Console.WriteLine(report.ToJsonString());
return result.Error is null ? 0 : 1;
