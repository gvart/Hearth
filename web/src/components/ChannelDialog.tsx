import { useState } from "react";
import {
  problemsOf,
  useDeleteNotifyChannel,
  useNotifyConfig,
  useSaveNotifyChannel,
  type NotifyChannelConfig,
} from "../api/admin.ts";
import { usePluginViews } from "../api/pluginviews.ts";
import { connectHash } from "../connect.ts";
import { pluginLabel, pluginPageHash } from "../pluginui.ts";
import { ConfirmDialog } from "./ConfirmDialog.tsx";
import { Modal } from "./Modal.tsx";
import { ProblemList } from "./SettingsPage.tsx";
import { Alert, Button, Form, FormField } from "./ui/index.tsx";
import { toast } from "./ui/toasts.ts";
import "./SettingsPage.css";

/** A channel's target, as the select holds it. */
const targetOf = (plugin: string, instance?: string) =>
  `${plugin}/${instance ?? ""}`;

/**
 * Adds or edits a notification channel: a name, and the notifier plugin instance it sends through
 * (ntfy, Telegram, or any plugin of kind notifier). The server, topic and tokens are that
 * instance's settings, on the plugin's page: none of them is typed here. Opened from an editor
 * (onSaved), it closes as soon as the channel is saved and hands back its name, for the editor to
 * pick.
 */
export function ChannelDialog({
  channel,
  onClose,
  onSaved,
}: {
  channel?: NotifyChannelConfig;
  onClose: () => void;
  onSaved?: (name: string) => void;
}) {
  const isNew = channel === undefined;
  const config = useNotifyConfig();
  const views = usePluginViews().data?.plugins ?? [];
  const notifiers = config.data?.notifiers ?? [];
  const targets = notifiers.flatMap((n) =>
    n.instances.map((i) => ({
      value: targetOf(n.plugin, i),
      plugin: n.plugin,
      instance: i,
      label: `${pluginLabel(views, n.plugin)} · ${i}`,
    })),
  );
  const [name, setName] = useState(channel?.name ?? "");
  const [target, setTarget] = useState(() =>
    channel ? targetOf(channel.plugin, channel.instance) : "",
  );
  const save = useSaveNotifyChannel();
  const problems = problemsOf(save.error);
  const picked =
    targets.find((t) => t.value === target) ??
    (isNew || target === "" ? targets[0] : undefined);
  const gone =
    !isNew && config.isSuccess && !targets.some((t) => t.value === target);

  const submit = () => {
    if (!picked) {
      return;
    }
    save.mutate(
      { name, edit: { plugin: picked.plugin, instance: picked.instance } },
      {
        onSuccess: () => {
          toast(`Channel ${name} saved. Every hub has it within seconds.`);
          if (onSaved) {
            onSaved(name);
          } else {
            onClose();
          }
        },
      },
    );
  };

  return (
    <Modal
      className="dialog dialog-wide"
      labelledBy="channel-title"
      onClose={onClose}
    >
      <header className="dialog-head">
        <h2 id="channel-title">
          {isNew ? "New channel" : `Edit ${channel.name}`}
        </h2>
        <button
          className="btn btn-ghost icon-btn"
          type="button"
          aria-label="Close"
          onClick={onClose}
        >
          ✕
        </button>
      </header>
      {/* Opened from another form (a template's questions): this submit is not that form's. */}
      <div
        onSubmit={(e) => {
          e.stopPropagation();
        }}
      >
        <Form
          label={isNew ? "New channel" : `Edit ${channel.name}`}
          onSubmit={() => {
            submit();
          }}
          error={
            problems.length > 0 ? (
              <>
                <strong>Not saved</strong>
                <ProblemList problems={problems} />
              </>
            ) : save.isError ? (
              `Not saved: ${save.error.message}`
            ) : undefined
          }
          secondaryActions={<Button onClick={onClose}>Cancel</Button>}
          actions={
            <Button
              variant="primary"
              type="submit"
              disabled={save.isPending}
              disabledReason={
                !picked
                  ? "No notifier instance to send through yet: set one up first."
                  : isNew && name === ""
                    ? "Give the channel a name."
                    : undefined
              }
            >
              {save.isPending ? "Saving…" : "Save channel"}
            </Button>
          }
        >
          {isNew ? (
            <FormField
              label="Name"
              hint="How automations name it, such as phone."
              constraintText="Lowercase letters, digits, - and _. Up to 64 characters."
            >
              <input
                id="channel-name"
                value={name}
                required
                maxLength={64}
                pattern="[a-z0-9_\-]+"
                autoComplete="off"
                spellCheck={false}
                onChange={(e) => {
                  setName(e.target.value);
                }}
              />
            </FormField>
          ) : null}
          {config.isPending ? (
            <p className="muted small">Loading the notifier plugins…</p>
          ) : config.isError ? (
            <Alert type="error" header="Could not load the notifier plugins">
              {config.error.message}
            </Alert>
          ) : targets.length === 0 ? (
            <NoNotifier
              installed={notifiers.map((n) => ({
                name: n.plugin,
                label: pluginLabel(views, n.plugin),
              }))}
            />
          ) : (
            <FormField
              label="Sends through"
              hint={
                <>
                  A notifier plugin&apos;s instance: its server, topic or chat
                  and tokens are set on the plugin&apos;s page, never here.{" "}
                  {picked ? (
                    <a href={pluginPageHash(picked.plugin, picked.instance)}>
                      Open its settings
                    </a>
                  ) : null}
                </>
              }
            >
              <select
                id="channel-target"
                value={picked?.value ?? target}
                onChange={(e) => {
                  setTarget(e.target.value);
                }}
              >
                {gone ? (
                  <option value={target} disabled>
                    {channel.plugin} · {channel.instance ?? "its only instance"}{" "}
                    (not set up)
                  </option>
                ) : null}
                {targets.map((t) => (
                  <option key={t.value} value={t.value}>
                    {t.label}
                  </option>
                ))}
              </select>
            </FormField>
          )}
          <p className="muted small">
            Saving asks for the admin password, unless you entered it in the
            last few minutes. Policy decides and the audit log records it.
          </p>
          {save.isPending ? (
            <p className="muted small" role="status">
              Saving. If policy holds this action, approve it on the Approvals
              page.
            </p>
          ) : null}
        </Form>
      </div>
    </Modal>
  );
}

/** What to do when no notifier plugin has an instance yet: set one up first. */
function NoNotifier({
  installed,
}: {
  installed: { name: string; label: string }[];
}) {
  return (
    <div className="empty" role="status">
      <h3>Set up ntfy or Telegram first</h3>
      <p className="muted">
        A channel sends through a notifier plugin&apos;s instance, which holds
        the server, the topic or chat and their tokens.{" "}
        {installed.length > 0 ? (
          <>
            Set one up:{" "}
            {installed.map((p, i) => (
              <span key={p.name}>
                {i > 0 ? ", " : null}
                <a href={pluginPageHash(p.name)}>{p.label}</a>
              </span>
            ))}
            , then come back.
          </>
        ) : (
          <>
            Turn on the official <strong>ntfy</strong> or{" "}
            <strong>Telegram</strong> plugin in{" "}
            <a href={connectHash({ purpose: "notify", back: window.location.hash })}>Connect a notifier</a>{" "}
            (it comes with Hearth, no download), set up an instance, then come
            back.
          </>
        )}
      </p>
    </div>
  );
}

/** Deletes a channel from notify.yaml. */
export function DeleteChannelDialog({
  name,
  onClose,
}: {
  name: string;
  onClose: () => void;
}) {
  const del = useDeleteNotifyChannel();
  const problems = problemsOf(del.error);
  return (
    <ConfirmDialog
      title={`Delete ${name}`}
      actionClass="dangerous"
      confirmLabel="Delete channel"
      pendingLabel="Deleting…"
      pending={del.isPending}
      error={
        del.isError
          ? problems.length > 0
            ? problems.map((p) => p.message).join(" ")
            : del.error.message
          : undefined
      }
      done={
        del.isSuccess ? (
          <>Deleted. Every hub stops using it within seconds.</>
        ) : undefined
      }
      asksPassword
      typeToConfirm={name}
      onConfirm={() => {
        del.mutate(name);
      }}
      onClose={onClose}
    >
      <p>
        The channel <strong className="mono">{name}</strong> is removed from{" "}
        <code>notify.yaml</code>; the plugin instance it sends through stays. A
        channel an automation or approval notifications still use cannot be
        deleted.
      </p>
    </ConfirmDialog>
  );
}
