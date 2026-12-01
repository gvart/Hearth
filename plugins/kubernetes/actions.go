// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/gvart/hearth/pkg/sdk"
)

const (
	defaultEvictRetry = 5 * time.Second
	defaultGonePoll   = time.Second
)

// dryRunCommands are the commands that answer a dry run.
var dryRunCommands = map[string]bool{}

func (x *kube) act(_ context.Context, _ *instance, c sdk.Command) (sdk.Result, error) {
	return sdk.Result{}, fmt.Errorf("unknown command %q", c.Name)
}
