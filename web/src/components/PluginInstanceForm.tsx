// The settings of a hub plugin's instance, drawn from its manifest's settings schema: one field per
// setting, the problem of each next to it, and its secrets write-only (set, replace, clear: their
// value is never shown, nor sent back). Saving shows what the instance will reach, then asks for the
// password again: it stores credentials and grants hosts (plugin.instance.create / .update).

import { useId, useState, type ReactNode } from "react";
import { ApiError } from "../api/client.ts";
import { usePluginRegistry } from "../api/pluginregistry.ts";
import {
  reviewInstance,
  useSaveInstance,
  type InstanceReview,
  type PluginInstance,
  type PluginInstances,
  type PluginView,
} from "../api/pluginviews.ts";
import {
  constraintOf,
  exampleOf,
  instanceBody,
  formFields,
  initialForm,
  isLongField,
  pinLines,
  plainHTTPFields,
  reopenSecret,
  serverFieldError,
  validate,
  visible,
  type FormField,
  type FormState,
  type ServerFieldError,
  type SettingsSchema,
} from "../pluginsettingsform.ts";
import type { HostPrefill } from "../hostplugins.ts";
import { ConfirmDialog } from "./ConfirmDialog.tsx";
import { RiskPill } from "./PluginBits.tsx";
import { Badge, Button, FormField as Field } from "./ui/index.tsx";
import { fieldIds } from "./ui/fieldids.ts";
import { toast } from "./ui/toasts.ts";
import { useLeaveGuard } from "./ui/useLeaveGuard.tsx";

const idRE = /^[A-Za-z0-9._-]{1,64}$/;

export function PluginInstanceForm({
  view,
  label,
  data,
  instance,
  prefill,
  onSaved,
  onCancel,
}: {
  view: PluginView;
  /** What the plugin is called on its page. */
  label: string;
  data: PluginInstances;
  /** The instance edited; none for a new one. */
  instance?: PluginInstance;
  /** For a new one: the host Add to <plugin> brought, its name and address filled in. Never a secret. */
  prefill?: HostPrefill;
  onSaved: (id: string) => void;
  onCancel?: () => void;
}) {
  const schema = data.settings_schema;
  const save = useSaveInstance(view.name);
  // The confirm rates the plugin as Enable did (Low, Medium or High access), not the save's action class.
  const installed = usePluginRegistry().data?.installed.find(
    (p) => p.name === view.name,
  );
  const [state, setState] = useState<FormState>(() =>
    initialForm(schema, instance?.settings ?? prefill?.settings, instance?.secrets),
  );
  const [id, setId] = useState(
    instance?.instance ?? (data.instances === "one" ? "default" : (prefill?.instance ?? "")),
  );
  const [touched, setTouched] = useState(false);
  const [server, setServer] = useState<ServerFieldError>();
  const [review, setReview] = useState<InstanceReview>();
  const [reviewing, setReviewing] = useState(false);
  const fields = formFields(schema);
  const errors = touched ? validate(schema, state) : {};
  const idError =
    touched && !instance && data.instances === "many" && !idRE.test(id)
      ? 'A name is 1-64 letters, digits, ".", "_" and "-".'
      : undefined;
  const decision = instance ? data.decisions.update : data.decisions.create;
  const [dirty, setDirty] = useState(false);
  const guard = useLeaveGuard(dirty, () => undefined);

  const edit = (next: FormState) => {
    setState(next);
    setDirty(true);
    setServer(undefined);
  };
  const body = () => instanceBody(id, schema, state);
  // A refusal next to its field; a stored secret the save would not keep opens to be typed again.
  const showRefusal = (e: ServerFieldError) => {
    const field = e.field;
    if (e.reenter && field) {
      setState((s) => reopenSecret(s, field));
    }
    setServer(e);
  };
  const fail = (err: Error) => {
    if (err instanceof ApiError && err.code === "reauth_cancelled") {
      return;
    }
    showRefusal(serverFieldError(err.message, schema));
  };

  return (
    <>
      <form
        className="form pv-form"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          setTouched(true);
          if (
            Object.keys(validate(schema, state)).length > 0 ||
            (!instance && data.instances === "many" && !idRE.test(id))
          ) {
            return;
          }
          setReviewing(true);
          reviewInstance(view.name, body())
            .then((r) => {
              setReview(r);
            })
            .catch(fail)
            .finally(() => {
              setReviewing(false);
            });
        }}
      >
        {!instance && data.instances === "many" ? (
          <Field
            label="Name"
            hint="Tells this connection from the others, such as home or lab."
            error={idError}
          >
            <input
              className="mono"
              value={id}
              required
              autoComplete="off"
              onChange={(e) => {
                setId(e.target.value);
                setDirty(true);
              }}
            />
          </Field>
        ) : null}

        {fields
          .filter((f) => visible(f, state))
          .map((f) => (
            <FieldInput
              key={f.name}
              f={f}
              state={state}
              error={
                (server?.field === f.name ? server.message : undefined) ??
                errors[f.name]
              }
              onChange={edit}
            />
          ))}

        {server && !server.field ? (
          <div className="error-box" role="alert">
            {server.message}
          </div>
        ) : null}
        {decision === "deny" ? (
          <div className="error-box" role="alert">
            Policy does not allow configuring plugin instances from the web UI.
          </div>
        ) : null}

        <div className="form-actions">
          {onCancel ? (
            <button className="btn btn-ghost" type="button" onClick={onCancel}>
              Cancel
            </button>
          ) : null}
          <Button
            variant="primary"
            type="submit"
            disabled={decision === "deny" || reviewing || save.isPending}
          >
            {reviewing ? "Checking…" : instance ? "Save" : `Set up ${label}`}
          </Button>
        </div>
      </form>
      {review ? (
        <ConfirmDialog
          title={instance ? `Save ${label}` : `Set up ${label}`}
          actionClass="dangerous"
          // A routine save confirms with the plain primary: the plugin's risk is its pill, the new
          // hosts are marked in the review, and policy and the password decide it the same either way.
          confirmVariant="primary"
          badge={installed ? <RiskPill entry={installed} /> : undefined}
          confirmLabel={instance ? "Save" : "Set up"}
          pendingLabel="Saving…"
          asksPassword
          pending={save.isPending}
          error={
            save.isError &&
            !(
              save.error instanceof ApiError &&
              save.error.code === "reauth_cancelled"
            )
              ? save.error.message
              : undefined
          }
          onConfirm={() => {
            save.mutate(
              { id: instance?.instance, body: body() },
              {
                onSuccess: (saved) => {
                  setReview(undefined);
                  setDirty(false);
                  toast(instance ? `Saved ${label}.` : `${label} is set up.`);
                  onSaved(saved.instance);
                },
                onError: (err) => {
                  if (
                    !(err instanceof ApiError) ||
                    err.code !== "reauth_cancelled"
                  ) {
                    const e = serverFieldError(err.message, schema);
                    if (e.field) {
                      setReview(undefined);
                      showRefusal(e);
                    }
                  }
                },
              },
            );
          }}
          onClose={() => {
            setReview(undefined);
            save.reset();
          }}
        >
          <ReviewLines review={review} schema={schema} />
        </ConfirmDialog>
      ) : null}
      {guard}
    </>
  );
}

/** What a save stores and grants: the hosts it will reach (new ones marked), the secrets it sets or clears. */
function ReviewLines({
  review,
  schema,
}: {
  review: InstanceReview;
  schema?: SettingsSchema;
}) {
  const title = (f: string) => schema?.properties[f]?.title || f;
  const plain = plainHTTPFields(review.settings, schema);
  return (
    <>
      <p>
        Hearth stores these settings and hands them to the plugin, which
        restarts with them.
      </p>
      <ul className="pv-review">
        {review.hosts.length > 0 ? (
          <li>
            Will reach{" "}
            {review.hosts.map((h, i) => (
              <span key={h}>
                {i > 0 ? ", " : ""}
                <span className="mono">{h}</span>
                {review.hosts_added.includes(h) ? (
                  <>
                    {" "}
                    <Badge tone="warn">new</Badge>
                  </>
                ) : null}
              </span>
            ))}
          </li>
        ) : (
          <li>Reaches no host of yours.</li>
        )}
        {review.secrets_set.length > 0 ? (
          <li>
            Sets {review.secrets_set.map(title).join(", ")}: stored sealed,
            never shown again.
          </li>
        ) : null}
        {pinLines(review).map((line) => (
          <li key={line} style={{ overflowWrap: "anywhere" }}>
            {line}
          </li>
        ))}
        {review.secrets_cleared.length > 0 ? (
          <li>
            Clears {review.secrets_cleared.map(title).join(", ")}
            {review.hosts_changed
              ? ": it reaches another host, so a stored secret is not sent there. Enter it again to keep it."
              : (review.pins_changed ?? []).length > 0
                ? ": the certificate it trusts changed, so a stored secret is not sent to another server. Enter it again to keep it."
                : (review.trust_changed ?? []).length > 0
                  ? `: ${(review.trust_changed ?? []).map(title).join(", ")} changed, so a stored secret is not sent to another server. Enter it again to keep it.`
                  : "."}
          </li>
        ) : null}
        {plain.length > 0 ? (
          <li>
            <Badge tone="warn">plain HTTP</Badge> {plain.join(", ")}{" "}
            {plain.length === 1 ? "is" : "are"} http://: what the plugin sends
            there, its tokens too, crosses the network unencrypted. Use https://
            unless it stays on a network you trust.
          </li>
        ) : null}
      </ul>
    </>
  );
}

/** One setting of an instance's form: its label, hint, rule and error, and the control its type calls for. */
export function FieldInput({
  f,
  state,
  error,
  onChange,
}: {
  f: FormField;
  state: FormState;
  error?: string;
  onChange: (s: FormState) => void;
}) {
  const field = f.field;
  const label = (
    <>
      {f.label}
      {f.required ? null : <span className="muted small"> (optional)</span>}
    </>
  );
  const constraint = constraintOf(f);
  const setValue = (v: string | boolean) => {
    onChange({ ...state, values: { ...state.values, [f.name]: v } });
  };
  const invalid = error ? "true" : undefined;

  if (field.secret) {
    return (
      <SecretInput
        f={f}
        state={state}
        label={label}
        error={error}
        constraint={constraint}
        invalid={invalid}
        onChange={onChange}
      />
    );
  }
  if (field.type === "boolean") {
    return <CheckField f={f} state={state} error={error} onChange={setValue} />;
  }
  const value =
    typeof state.values[f.name] === "string"
      ? (state.values[f.name] as string)
      : "";
  const example = exampleOf(f.hint) ?? (field.format === "url" ? "https://10.0.0.5" : field.format === "hostport" ? "10.0.0.5:8080" : undefined);
  return (
    <Field label={label} hint={f.hint} constraintText={constraint} error={error}>
      {field.enum && field.enum.length > 0 ? (
        <select
          value={value}
          aria-invalid={invalid}
          onChange={(e) => {
            setValue(e.target.value);
          }}
        >
          {f.required && value !== "" ? null : <option value="">—</option>}
          {field.enum.map((o) => (
            <option key={o} value={o}>
              {o}
            </option>
          ))}
        </select>
      ) : field.type === "array" || isLongField(field) ? (
        <textarea
          className={isLongField(field) ? "pv-textarea mono" : "pv-textarea"}
          rows={isLongField(field) ? 4 : Math.min(6, Math.max(3, value.split("\n").length + 1))}
          spellCheck={false}
          autoComplete="off"
          value={value}
          aria-invalid={invalid}
          onChange={(e) => {
            setValue(e.target.value);
          }}
        />
      ) : (
        <input
          className={field.format ? "mono" : undefined}
          inputMode={
            field.type === "number" || field.type === "integer"
              ? "decimal"
              : field.format === "url"
                ? "url"
                : undefined
          }
          placeholder={example}
          autoComplete="off"
          spellCheck={false}
          value={value}
          aria-invalid={invalid}
          onChange={(e) => {
            setValue(e.target.value);
          }}
        />
      )}
    </Field>
  );
}

/** A secret: Set with Replace and Clear once stored, a password box otherwise. Never its value. */
function SecretInput({
  f,
  state,
  label,
  error,
  constraint,
  invalid,
  onChange,
}: {
  f: FormField;
  state: FormState;
  label: ReactNode;
  error?: string;
  constraint?: string;
  invalid?: "true";
  onChange: (s: FormState) => void;
}) {
  const s = state.secrets[f.name] ?? {
    set: false,
    mode: "keep" as const,
    value: "",
  };
  const put = (next: Partial<typeof s>) => {
    onChange({
      ...state,
      secrets: { ...state.secrets, [f.name]: { ...s, ...next } },
    });
  };
  const typing = !s.set || s.mode === "replace";
  const base = useId();
  const controlId = `${base}-control`;
  const ids = fieldIds(base, { hint: Boolean(f.hint), error: Boolean(error), constraint: Boolean(constraint) });
  return (
    <div className="field">
      {typing ? (
        <label className="field-label" htmlFor={controlId}>
          {label}
        </label>
      ) : (
        <span className="field-label">{label}</span>
      )}
      {ids.hint ? (
        <span id={ids.hint} className="field-description">
          {f.hint}
        </span>
      ) : null}
      {typing ? (
        <span className="pv-secret-row">
          {isLongField(f.field) ? (
            // A certificate, a key: pasted whole, so a text area (a password box drops its line
            // breaks), its characters masked.
            <textarea
              className="pv-textarea pv-masked mono"
              rows={3}
              autoComplete="off"
              spellCheck={false}
              value={s.value}
              id={controlId}
              aria-describedby={ids.describedBy}
              aria-invalid={invalid}
              placeholder={s.set ? "A new value" : undefined}
              onChange={(e) => {
                put({ mode: "replace", value: e.target.value });
              }}
            />
          ) : (
            <input
              type="password"
              autoComplete="new-password"
              spellCheck={false}
              value={s.value}
              id={controlId}
              aria-describedby={ids.describedBy}
              aria-invalid={invalid}
              placeholder={s.set ? "A new value" : undefined}
              onChange={(e) => {
                put({ mode: "replace", value: e.target.value });
              }}
            />
          )}
          {s.set ? (
            <Button
              variant="ghost"
              small
              onClick={() => {
                put({ mode: "keep", value: "" });
              }}
            >
              Keep the stored one
            </Button>
          ) : null}
        </span>
      ) : (
        <span className="pv-secret-row">
          {s.mode === "clear" ? (
            <Badge tone="warn">Cleared when you save</Badge>
          ) : (
            <Badge tone="ok">Set</Badge>
          )}
          <span className="muted small">
            {s.mode === "clear" ? "" : "Stored sealed. Hearth never shows it."}
          </span>
          <span className="pv-secret-actions">
            {s.mode === "clear" ? (
              <Button
                variant="ghost"
                small
                onClick={() => {
                  put({ mode: "keep" });
                }}
              >
                Undo
              </Button>
            ) : (
              <>
                <Button
                  small
                  onClick={() => {
                    put({ mode: "replace", value: "" });
                  }}
                >
                  Replace
                </Button>
                <Button
                  variant="ghost"
                  small
                  onClick={() => {
                    put({ mode: "clear", value: "" });
                  }}
                >
                  Clear
                </Button>
              </>
            )}
          </span>
        </span>
      )}
      {ids.error ? (
        <span id={ids.error} className="error" role="alert">
          {error}
        </span>
      ) : null}
      {ids.constraint ? (
        <span id={ids.constraint} className="field-constraint">
          {constraint}
        </span>
      ) : null}
    </div>
  );
}

/** A yes/no setting: the box and its name in one label, the description under it, never in its name. */
function CheckField({
  f,
  state,
  error,
  onChange,
}: {
  f: FormField;
  state: FormState;
  error?: string;
  onChange: (v: boolean) => void;
}) {
  const base = useId();
  const ids = fieldIds(base, { hint: Boolean(f.hint), error: Boolean(error), constraint: false });
  return (
    <div className="field field-check">
      <label className="check-row">
        <input
          type="checkbox"
          checked={state.values[f.name] === true}
          aria-describedby={ids.describedBy}
          aria-invalid={error ? "true" : undefined}
          onChange={(e) => {
            onChange(e.target.checked);
          }}
        />
        {f.label}
      </label>
      {ids.hint ? (
        <span id={ids.hint} className="field-description">
          {f.hint}
        </span>
      ) : null}
      {ids.error ? (
        <span id={ids.error} className="error" role="alert">
          {error}
        </span>
      ) : null}
    </div>
  );
}
