//go:build js && wasm

package main

import (
	"syscall/js"
	"testing"
	"time"
)

func TestMainRegistersClient(t *testing.T) {
	go main()
	deadline := time.Now().Add(time.Second)
	for js.Global().Get("phosphorSSH").IsUndefined() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	api := js.Global().Get("phosphorSSH")
	if api.Type() != js.TypeObject || api.Get("connect").Type() != js.TypeFunction {
		t.Fatal("client was not registered")
	}
}
