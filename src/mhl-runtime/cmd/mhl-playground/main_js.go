package main

import (
	"context"
	"encoding/json"
	"syscall/js"
	"time"

	"github.com/mh-language/mhl-core-runtime/internal/playground"
)

func main() {
	var session playground.Session
	// The worker accepts one request at a time. Return from the JS callback so
	// Go can wait for timers without blocking the worker's event loop.
	js.Global().Set("runMHL", js.FuncOf(func(_ js.Value, args []js.Value) any {
		payload, reply := args[0].String(), args[1]
		go func() {
			var request playground.Request
			var result playground.Result
			if err := json.Unmarshal([]byte(payload), &request); err != nil {
				result = playground.Result{State: "error", Error: err.Error()}
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				result = session.Run(ctx, request)
			}
			data, err := json.Marshal(result)
			if err != nil {
				data, _ = json.Marshal(playground.Result{State: "error", Log: result.Log, Error: err.Error()})
			}
			reply.Invoke(string(data))
		}()
		return nil
	}))
	select {}
}
