// SPDX-License-Identifier: AGPL-3.0-only

// Command wasmcompile compiles WASM modules into a wazero compilation cache
// directory, for the plugin tests. The tests run under -race, where wazero's
// compiler is many times slower: built without it, this fills the cache the
// tests' runtimes then read, so that each module is compiled once, quickly.
//
// Usage: wasmcompile <cache dir> <module.wasm>...
package main

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/tetratelabs/wazero"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: wasmcompile <cache dir> <module.wasm>...")
		os.Exit(2)
	}
	ctx := context.Background()
	cache, err := wazero.NewCompilationCacheWithDir(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed bool
	)
	for _, path := range os.Args[2:] {
		wg.Go(func() {
			if err := compile(ctx, cache, path); err != nil {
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
func compile(ctx context.Context, cache wazero.CompilationCache, path string) error {
	b, err := os.ReadFile(path) //nolint:gosec // a module the tests built
	if err != nil {
		return err
	}
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCompilationCache(cache).WithCloseOnContextDone(true))
	defer func() { _ = rt.Close(ctx) }()
	_, err = rt.CompileModule(ctx, b)
	return err
}
