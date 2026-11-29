import { ApiError } from '../api/client.ts';

/** What a change's errors say, beyond the hub's own message. */
export function changeError(err: Error): string | undefined {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'reauth_cancelled':
        return undefined;
      case 'index_changed':
        return 'What the source offers changed since you opened this. Close, review the plugin again and retry.';
      case 'pin_mismatch':
        return `The module downloaded is not the one pinned, so nothing was installed. ${err.message}`;
      case 'module_changed':
        return `The release now holds another module than the one you reviewed, so nothing was installed. ${err.message}`;
      case 'index_untrusted':
        return `The plugin index is not signed by a key this hub trusts, so nothing was installed. ${err.message}`;
      case 'index_replay':
        return `The index is older than one this hub read before: it may hide a withdrawal, so it is refused. ${err.message}`;
      case 'index_expired':
        return 'That index has expired: nothing new installs or updates from it until its publisher signs it again.';
      case 'revoked':
        return `Its publisher withdrew it, and it cannot be installed again, from any source. ${err.message}`;
      case 'reserved_name':
        return `That name belongs to an official plugin, so a community or custom plugin cannot take it. ${err.message}`;
      case 'repo_changed':
        return `The repo was renamed, transferred or re-created since it was installed, so it is not updated. ${err.message}`;
      case 'not_plugin':
        return `That release is not a WASM plugin the hub can run. ${err.message}`;
      case 'changed_on_disk':
        return `The drop-in changed on disk since you reviewed it. Reload and review it again. ${err.message}`;
      case 'installed':
        return `A plugin of that name is installed already. ${err.message}`;
      case 'up_to_date':
        return 'It is at the newest version its source offers.';
      case 'downgrade':
        return `That is an older version: pick it in the version list to confirm a downgrade. ${err.message}`;
      case 'not_in_index':
        return `The index does not list that plugin. ${err.message}`;
      case 'forbidden':
        return 'Policy denies this.';
      case 'invalid_settings':
        return `The hub refuses these settings: ${err.message}`;
      case 'settings_unchanged':
        return 'These are the settings it runs with already.';
      case 'index_in_use':
        return `A plugin installed from that index needs it: remove the plugin first. ${err.message}`;
      case 'index_exists':
        return 'That index is added already.';
    }
  }
  return err.message;
}
