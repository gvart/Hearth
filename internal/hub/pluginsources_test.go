// SPDX-License-Identifier: AGPL-3.0-only

package hub

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gvart/hearth/internal/plugins"
	"github.com/gvart/hearth/internal/policy"
)

// TestPluginIndexesAddRemove: an admin adds a custom index only with the
// password again, only one that verifies with its keys, audited; its
// plugins are then offered as custom; it is removed only once no plugin
// installed from it needs it.
func TestPluginIndexesAddRemove(t *testing.T) {
	reg := newTestRegistry(t)
	v1 := reg.module("1.0.0")
	reg.publish(v1)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(nil, t.TempDir()))
	f.api.argon = testArgon
	cookie := registrySession(t, f)
	key := base64.StdEncoding.EncodeToString(reg.pub)
	body := fmt.Sprintf(`{"url":%q,"keys":[%q]}`, reg.index, key)

	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/indexes", body, staleSession(t, f)); errorCode(t, resp) != "reauth_required" {
		t.Fatalf("add without re-auth = %d %s", resp.StatusCode, resp.body)
	}
	other, _ := newIndexKeyB64(t)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/indexes", fmt.Sprintf(`{"url":%q,"keys":[%q]}`, reg.index, other), cookie); errorCode(t, resp) != "index_untrusted" {
		t.Fatalf("add with a key that does not verify = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/indexes", fmt.Sprintf(`{"url":%q}`, reg.index), cookie); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("add without a key = %d %s", resp.StatusCode, resp.body)
	}
	resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/indexes", body, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add = %d %s", resp.StatusCode, resp.body)
	}
	added := decode[PluginIndexJSON](t, resp)
	if added.Tier != plugins.TierCustom || added.Plugins != 1 || added.Serial != 1 {
		t.Fatalf("added %+v", added)
	}
	if e := auditOf(t, f, policy.PluginIndexAdd); len(e) != 2 || e[0].Decision != policy.Allow || !strings.Contains(string(e[0].Detail), plugins.KeyID(reg.pub)) {
		t.Fatalf("index add audit %+v", e)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/indexes", body, cookie); errorCode(t, resp) != "index_exists" {
		t.Fatalf("add twice = %d %s", resp.StatusCode, resp.body)
	}

	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if !got.Enabled || len(got.Indexes) != 1 || got.Indexes[0].Builtin || len(got.Available) != 1 ||
		got.Available[0].Tier != plugins.TierCustom || got.Available[0].Index != reg.index || got.Decisions["index_add"] != policy.Allow {
		t.Fatalf("registry %+v", got)
	}
	a := got.Available[0]
	install := fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"index":%q}`, a.SHA256, a.Digest, reg.index)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", install, cookie); resp.StatusCode != http.StatusCreated {
		t.Fatalf("install = %d %s", resp.StatusCode, resp.body)
	}
	// The installing hub keeps the module for the other masters.
	if _, err := os.Stat(filepath.Join(f.api.pluginBlobs.dir, v1.SHA256)); err != nil {
		t.Fatalf("module not kept: %v", err)
	}

	path := "/api/v1/plugin-registry/indexes/" + added.ID
	if resp := f.do(t, http.MethodDelete, path, "", cookie); errorCode(t, resp) != "index_in_use" {
		t.Fatalf("remove an index in use = %d %s", resp.StatusCode, resp.body)
	}
	if resp := f.do(t, http.MethodDelete, "/api/v1/plugin-registry/lamp", "", cookie); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove the plugin = %d %s", resp.StatusCode, resp.body)
	}
	if _, err := os.Stat(filepath.Join(f.api.pluginBlobs.dir, v1.SHA256)); !os.IsNotExist(err) {
		t.Fatalf("module left after removal: %v", err)
	}
	if resp := f.do(t, http.MethodDelete, path, "", cookie); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginIndexRemove); len(e) != 1 || e[0].Decision != policy.Allow {
		t.Fatalf("index remove audit %+v", e)
	}
	if resp := f.do(t, http.MethodDelete, path, "", cookie); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("remove twice = %d", resp.StatusCode)
	}
}

func newIndexKeyB64(t *testing.T) (string, *testRegistry) {
	t.Helper()
	r := newTestRegistry(t)
	return base64.StdEncoding.EncodeToString(r.pub), r
}

// TestPluginRegistryBrowseAppliesRevocations: opening Browse reads the
// indexes, and a revocation in one stops the plugin and is audited.
func TestPluginRegistryBrowseAppliesRevocations(t *testing.T) {
	reg := newTestRegistry(t)
	v1 := reg.module("1.0.0")
	reg.publish(v1)
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(reg, t.TempDir()))
	f.api.argon = testArgon
	cookie := registrySession(t, f)
	putInstalled(t, installsOf(f), v1)

	reg.publishIndex(plugins.Index{Plugins: []plugins.IndexEntry{v1}, Revoked: []plugins.Revocation{{SHA256: v1.SHA256, Reason: "steals tokens"}}})
	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if len(got.Installed) != 1 || got.Installed[0].Revoked != "steals tokens" {
		t.Fatalf("installed %+v", got.Installed)
	}
	if e := auditOf(t, f, policy.PluginRevoke); len(e) != 1 || e[0].ActorKind != policy.ActorHub {
		t.Fatalf("plugin.revoke audit %+v", e)
	}
	// An older copy of the index, without the revocation, is refused.
	reg.serial = 0
	reg.publish(v1)
	got = decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if !strings.Contains(got.Indexes[0].Error, "serial") {
		t.Fatalf("replayed index %+v", got.Indexes)
	}
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/review", reviewBody("update", "lamp", "", "{}", ""), cookie); errorCode(t, resp) != "index_replay" {
		t.Fatalf("update from a replayed index = %d %s", resp.StatusCode, resp.body)
	}
}

// TestPluginRegistryDropInDescription: a drop-in of manifest 2 is listed
// with its description, so it can be told apart before it is enabled.
func TestPluginRegistryDropInDescription(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(plugins.DropInsDir(dataDir), "lamp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plugins.DropInsDir(dataDir), 0o700); err != nil { //nolint:gosec // a directory
		t.Fatal(err)
	}
	man := "manifest: 2\nname: lamp\nversion: 1.0.0\nruntime: wasm\nmodule: lamp.wasm\ndescription: Lamps you turn on and off.\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.DropInManifest), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lamp.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(nil, dataDir))
	f.api.argon = testArgon
	cookie := registrySession(t, f)
	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if len(got.DropIns) != 1 || got.DropIns[0].Error != "" || got.DropIns[0].Description != "Lamps you turn on and off." {
		t.Fatalf("drop-ins %+v", got.DropIns)
	}
}

// TestPluginRegistryDropIns: a drop-in is listed, enabled only as reviewed,
// and listed as changed once its files change.
func TestPluginRegistryDropIns(t *testing.T) {
	dataDir := t.TempDir()
	dir := filepath.Join(plugins.DropInsDir(dataDir), "lamp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plugins.DropInsDir(dataDir), 0o700); err != nil { //nolint:gosec // a directory
		t.Fatal(err)
	}
	man := "protocol: 1\nname: lamp\nversion: 1.0.0\nruntime: wasm\ncommand: ./lamp.wasm\ncapabilities: [command]\n"
	if err := os.WriteFile(filepath.Join(dir, plugins.DropInManifest), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lamp.wasm"), []byte("\x00asm\x01\x00\x00\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newAPIFixture(t, true, withPolicy(policy.Config{}), withPluginRegistry(nil, dataDir))
	f.api.argon = testArgon
	cookie := registrySession(t, f)

	got := decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if len(got.DropIns) != 1 || got.DropIns[0].Name != "lamp" || got.DropIns[0].Enabled || got.DropIns[0].Error != "" {
		t.Fatalf("drop-ins %+v", got.DropIns)
	}
	rv := review(t, f, cookie, `{"action":"install","name":"lamp","dropin":true,"settings":{}}`)
	if rv.Entry.Tier != plugins.TierCustom || rv.Entry.Kind != plugins.KindDropIn || rv.Source != dir {
		t.Fatalf("review %+v", rv)
	}
	body := fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"dropin":true}`, rv.Entry.SHA256, rv.Entry.Digest)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/install", body, cookie); resp.StatusCode != http.StatusCreated {
		t.Fatalf("enable = %d %s", resp.StatusCode, resp.body)
	}
	if e := auditOf(t, f, policy.PluginRegistryInstall); len(e) != 1 || !strings.Contains(string(e[0].Detail), `"kind":"dropin"`) {
		t.Fatalf("enable audit %+v", e)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = decode[PluginRegistryJSON](t, f.do(t, http.MethodGet, "/api/v1/plugin-registry", "", cookie))
	if d := got.DropIns[0]; !d.Enabled || !d.Changed {
		t.Fatalf("changed drop-in %+v", d)
	}
	// The digest reviewed before the change does not approve it.
	body = fmt.Sprintf(`{"name":"lamp","version":"1.0.0","sha256":%q,"digest":%q,"dropin":true}`, rv.Entry.SHA256, rv.Entry.Digest)
	if resp := f.do(t, http.MethodPost, "/api/v1/plugin-registry/update", body, cookie); errorCode(t, resp) != "index_changed" {
		t.Fatalf("approve with an old digest = %d %s", resp.StatusCode, resp.body)
	}
}
