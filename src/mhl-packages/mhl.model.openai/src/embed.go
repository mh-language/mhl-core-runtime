package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v4"
)

// The limits of one request to POST /embeddings: at most embedBatchInputs
// texts and embedBatchBytes bytes of text. A token is at least one byte, so
// the bytes keep a request under the API's 300,000 tokens. A call with more
// is split into requests, made one after the other. Variables, for tests.
var (
	embedBatchInputs = 2048
	embedBatchBytes  = 300_000

	// embedReplyLimit is the most bytes one call's vectors may take encoded:
	// the host reads a reply line of at most maxLine, envelope included.
	embedReplyLimit = maxLine - 1024
)

// embedArgs are embed's parameters, in order.
var embedArgs = []string{"input", "task"}

// embedTasks are what task may say. OpenAI's models embed a query and a
// document the same way: it is accepted, so a workflow can switch providers,
// and it changes nothing.
var embedTasks = []string{"document", "query"}

// embedRequest is embed's arguments: the texts, whether input was one
// string (the reply is then one vector), and the task.
type embedRequest struct {
	Texts []string
	One   bool
	Task  string
}

func readEmbedRequest(p callParams) (embedRequest, error) {
	if len(p.Args) > len(embedArgs) {
		return embedRequest{}, fmt.Errorf("embed: takes input and task, not %d arguments", len(p.Args))
	}
	args := map[string]json.RawMessage{}
	for i, raw := range p.Args {
		args[embedArgs[i]] = raw
	}
	for name, raw := range p.NamedArgs {
		if !slices.Contains(embedArgs, name) {
			return embedRequest{}, fmt.Errorf("embed: unknown argument %q: it takes input and task", name)
		}
		if _, twice := args[name]; twice {
			return embedRequest{}, fmt.Errorf("embed: %s is given twice", name)
		}
		args[name] = raw
	}

	var req embedRequest
	raw, ok := args["input"]
	if !ok || isNull(raw) {
		return embedRequest{}, fmt.Errorf("embed: input is required: a string, or an array of strings")
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		req.Texts, req.One = []string{one}, true
	} else {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return embedRequest{}, fmt.Errorf("embed: input must be a string or an array of strings")
		}
		req.Texts = make([]string, len(items))
		for i, item := range items {
			if err := json.Unmarshal(item, &req.Texts[i]); err != nil {
				return embedRequest{}, fmt.Errorf("embed: input[%d] is not a string", i)
			}
		}
	}
	for i, s := range req.Texts {
		if strings.TrimSpace(s) == "" {
			if req.One {
				return embedRequest{}, fmt.Errorf("embed: input is empty")
			}
			return embedRequest{}, fmt.Errorf("embed: input[%d] is empty", i)
		}
	}

	if raw, ok := args["task"]; ok && !isNull(raw) {
		if err := json.Unmarshal(raw, &req.Task); err != nil || !slices.Contains(embedTasks, req.Task) {
			return embedRequest{}, fmt.Errorf("embed: task must be one of %s, not %s", strings.Join(embedTasks, ", "), raw)
		}
	}
	return req, nil
}

func isNull(raw json.RawMessage) bool { return strings.TrimSpace(string(raw)) == "null" }

// embed returns the vector of each text: one vector when input was a
// string, else an array of them in input's order. An empty array is
// answered without a request.
func embed(ctx context.Context, api modelAPI, cfg config, req embedRequest) (any, error) {
	out := vectors{total: len(req.Texts), list: []json.RawMessage{}}
	for _, batch := range batches(req.Texts, embedBatchInputs, embedBatchBytes) {
		params := openai.EmbeddingNewParams{
			Model: openai.EmbeddingModel(cfg.EmbeddingModel),
			Input: openai.EmbeddingNewParamsInputUnion{OfArrayOfStrings: batch},
		}
		if cfg.EmbeddingDimensions > 0 {
			params.Dimensions = openai.Int(cfg.EmbeddingDimensions)
		}
		resp, err := api.Embed(ctx, params)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("openai api: %w", err)
		}
		got, err := batchVectors(resp, len(batch))
		if err != nil {
			return nil, err
		}
		// Checked after each request: a call whose vectors cannot fit in a
		// reply stops before it pays for the rest.
		if err := out.add(got); err != nil {
			return nil, err
		}
	}
	if req.One {
		return out.list[0], nil
	}
	return out.list, nil
}

// batches splits texts into requests of at most maxInputs texts and
// maxBytes bytes; a longer text has a request of its own.
func batches(texts []string, maxInputs, maxBytes int) [][]string {
	var all [][]string
	start, size := 0, 0
	for i, s := range texts {
		if i > start && (i-start == maxInputs || size+len(s) > maxBytes) {
			all = append(all, texts[start:i])
			start, size = i, 0
		}
		size += len(s)
	}
	if start < len(texts) {
		all = append(all, texts[start:])
	}
	return all
}

// batchVectors is the vectors of one response, in the order of its inputs:
// the API numbers them with index.
func batchVectors(resp *openai.CreateEmbeddingResponse, n int) ([]json.RawMessage, error) {
	if len(resp.Data) != n {
		return nil, fmt.Errorf("openai api: %d embeddings for %d inputs", len(resp.Data), n)
	}
	out := make([]json.RawMessage, n)
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= int64(n) || out[d.Index] != nil {
			return nil, fmt.Errorf("openai api: embedding index %d for %d inputs", d.Index, n)
		}
		values, err := embeddingValues(d.Embedding)
		if err != nil {
			return nil, fmt.Errorf("openai api: embedding %d: %w", d.Index, err)
		}
		if out[d.Index], err = vectorJSON(values); err != nil {
			return nil, fmt.Errorf("openai api: embedding %d: %w", d.Index, err)
		}
	}
	return out, nil
}

// embeddingValues is one embedding's numbers: an array of floats, the API's
// default, or the base64 of little-endian float32s, which an
// OpenAI-compatible server may send.
func embeddingValues(u openai.EmbeddingEmbeddingUnion) ([]float64, error) {
	if len(u.OfFloatArray) > 0 {
		return u.OfFloatArray, nil
	}
	if u.OfString == "" {
		return nil, fmt.Errorf("no numbers")
	}
	b, err := base64.StdEncoding.DecodeString(u.OfString)
	if err != nil || len(b)%4 != 0 {
		return nil, fmt.Errorf("neither an array of numbers nor base64 float32s")
	}
	values := make([]float64, len(b)/4)
	for i := range values {
		values[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
	}
	return values, nil
}

// vectorJSON is one vector as a JSON array, each number the shortest text
// that reads back as the same float32: the precision the models' vectors
// carry, in about half the bytes of float64 text.
func vectorJSON(values []float64) (json.RawMessage, error) {
	b := make([]byte, 0, len(values)*12+2)
	b = append(b, '[')
	for i, v := range values {
		f := float32(v)
		if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
			return nil, fmt.Errorf("value %d is not a finite number", i)
		}
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendFloat(b, float64(f), 'g', -1, 32)
	}
	return append(b, ']'), nil
}

// vectors collects the encoded vectors of one call, and fails it as soon as
// they would not fit in a reply.
type vectors struct {
	list  []json.RawMessage
	size  int // bytes encoded, a comma after each
	total int // texts of the call
}

func (vs *vectors) add(batch []json.RawMessage) error {
	for _, v := range batch {
		vs.list = append(vs.list, v)
		vs.size += len(v) + 1
	}
	if len(vs.list) == 0 {
		return nil
	}
	// The vectors still to come are about as long as these.
	each := vs.size / len(vs.list)
	if projected := vs.size + (vs.total-len(vs.list))*each; projected > embedReplyLimit {
		return fmt.Errorf("embed: the vectors of %d texts take about %d bytes encoded, more than a reply carries (%d): embed at most %d texts per call",
			vs.total, projected, embedReplyLimit, max(1, embedReplyLimit/each))
	}
	return nil
}
