// SPDX-License-Identifier: AGPL-3.0-only

// Command wasmcompile compiles WASM modules into a wazero compilation cache
// directory, for the plugin tests. The tests run under -race, where wazero's
// compiler is many times slower: built without it, this fills the cache the
// tests' runtimes then read, so that each module is compiled once, quickly.
//
// Usage: wasmcompile [-nostop] <cache dir> <module.wasm>...
//
// -nostop compiles them for a runtime without stop on cancel, as a test
// with Options.noStopOnCancel runs them.
package main

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/tetratelabs/wazero"
)

func main() {
	args := os.Args[1:]
	stop := true
	if len(args) > 0 && args[0] == "-nostop" {
		stop, args = false, args[1:]
	}
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: wasmcompile [-nostop] <cache dir> <module.wasm>...")
		os.Exit(2)
	}
	ctx := context.Background()
	cache, err := wazero.NewCompilationCacheWithDir(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed bool
	)
	for _, path := range args[1:] {
		wg.Go(func() {
			if err := compile(ctx, cache, path, stop); err != nil {
				mu.Lock()
				failed = true
				mu.Unlock()
				fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			}
		})
	}
	wg.Wait()
	if failed {
		os.Exit(1)
	}
}

// compile compiles the module at path into cache, in a runtime configured
// as a plugin's (internal/plugins wasmRuntimeFor): wazero keeps a module
// compiled otherwise apart.
func compile(ctx context.Context, cache wazero.CompilationCache, path string, stop bool) error {
	b, err := os.ReadFile(path) //nolint:gosec // a module the tests built
	if err != nil {
		return err
	}
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCompilationCache(cache).WithCloseOnContextDone(stop))
	defer func() { _ = rt.Close(ctx) }()
	_, err = rt.CompileModule(ctx, b)
	return err
}
