// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gvart/hearth/internal/policy"
)

// HubAddressJSON is one LAN address of the hub machine.
type HubAddressJSON struct {
	Address string `json:"address"`
	// InCertificate says whether the hub certificate names it: an agent
	// checks the hub's name, so only such an address works in an install
	// command.
	InCertificate bool `json:"in_certificate"`
}

// hubAddresses serves the hub machine's LAN addresses, for the Add device
// dialog of a page open at a loopback address, whose install command would
// work on this machine only. It is the policy action hub.addresses.read,
// one audited read.
func (a *api) hubAddresses(w http.ResponseWriter, r *http.Request) {
	out := []HubAddressJSON{}
	err := a.policy.Do(r.Context(), policy.Request{
		ActorKind: policy.ActorWeb, ActorID: remoteHost(r), Action: policy.HubAddresses, Target: "hub",
	}, func(context.Context) error {
		addrs, err := a.lanAddrs()
		if err != nil {
			return err
		}
		cert := a.certHosts()
		for _, ip := range addrs {
			s := ip.String()
			out = append(out, HubAddressJSON{
				Address:       s,
				InCertificate: slices.ContainsFunc(cert, func(h string) bool { return strings.EqualFold(h, s) }),
			})
		}
		return nil
	})
	if err != nil {
		a.writeActionError(w, r, "list the hub's addresses", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Addresses []HubAddressJSON `json:"addresses"`
	}{Addresses: out})
}
