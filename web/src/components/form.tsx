import { useId, useRef, useState } from "react";
import { ApiError } from "@/api";
import { Button } from "@/components/ui/button";
import { listLabels, savedAsNote, sentence, type Problem } from "@/lib/forms";
import { cn } from "@/lib/utils";

// The pieces every create form shares (issue 474): a field that shows its own mistake and the reason next to it, a
// button that says what is still to do, and the server's answer shown where it belongs.

export const inputClass = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-body outline-none focus:border-accent";
export const proseInputClass = cn(inputClass, "font-sans");

// What a control needs to belong to its Field: the label points at it, the mistake and the hint describe it.
export type FieldProps = { id: string; "data-field": string; "aria-invalid"?: true; "aria-describedby"?: string; "aria-required"?: true };

export function Field({ name, label, hint, error, optional, className, children }: {
  name: string; label: string; hint?: React.ReactNode; error?: string; optional?: boolean; className?: string;
  children: (p: FieldProps) => React.ReactNode;
}) {
  const id = useId();
  const described = [hint ? `${id}-hint` : "", error ? `${id}-error` : ""].filter(Boolean).join(" ");
  return (
    <div className={className}>
      <label htmlFor={id} className="mb-1 block text-muted">{label}{optional && <span className="text-muted"> (optional)</span>}</label>
      {children({ id, "data-field": name, ...(error && { "aria-invalid": true as const }), ...(described && { "aria-describedby": described }), ...(!optional && { "aria-required": true as const }) })}
      {hint && <p id={`${id}-hint`} className="mt-1 text-small text-muted">{hint}</p>}
      <FieldError id={`${id}-error`} error={error} />
    </div>
  );
}

// The mistake and its reason, in words. Not only red: the text says what is wrong.
export function FieldError({ id, error }: { id?: string; error?: string }) {
  return error ? <p id={id} role="alert" className="mt-1 text-small text-bad">{error}</p> : null;
}

// A display name with the object name the console makes from it ("Saved as z-ai-glm-5-3").
export function NameField({ value, onChange, error, label = "Name", placeholder, hint, naming, autoFocus }: {
  autoFocus?: boolean; value: string; onChange: (v: string) => void; error?: string; label?: string; placeholder?: string; hint?: React.ReactNode;
  naming?: { max: number; fallback: string; taken: ReadonlySet<string>; opSuffix?: string };
}) {
  const note = naming ? savedAsNote(value, naming.max, naming.fallback, naming.taken, naming.opSuffix) : null;
  return (
    <div>
      <Field name="displayName" label={label} error={error} hint={hint ?? "Any characters. This is the name the console shows."}>
        {(p) => <input {...p} className={proseInputClass} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} autoComplete="off" autoFocus={autoFocus} />}
      </Field>
      {note && (
        <p className="mt-1 text-small text-muted" data-testid="saved-as">
          Saved as <span className="font-mono text-ink" data-testid="saved-as-name">{note.name}</span>
          . kubectl and the CLI use this name.{note.why && ` ${note.why}`}
        </p>
      )}
    </div>
  );
}

// A short fingerprint of the form's values, for "has anything changed". The values hold keys and key files: the page keeps
// only this number, never a copy of them.
const fingerprint = (values: unknown) => {
  const t = JSON.stringify(values) ?? "";
  let a = 0xdeadbeef, b = 0x41c6ce57; // cyrb53
  for (let i = 0; i < t.length; i++) { const c = t.charCodeAt(i); a = Math.imul(a ^ c, 2654435761); b = Math.imul(b ^ c, 1597334677); }
  a = Math.imul(a ^ (a >>> 16), 2246822507) ^ Math.imul(b ^ (b >>> 13), 3266489909);
  b = Math.imul(b ^ (b >>> 16), 2246822507) ^ Math.imul(a ^ (a >>> 13), 3266489909);
  return `${t.length}:${(b >>> 0).toString(16)}${(a >>> 0).toString(16)}`;
};

type Mutation = { isError: boolean; error: Error | null; isPending: boolean; submittedAt: number };

// The answer to the last request, for as long as the form still holds what was sent: a person who edits a field
// has dealt with that answer, so it goes away. submitted: the values at the moment the person pressed the button. A
// person who corrects a value while the request runs has dealt with the answer too, so the values to compare are those
// of the press, not those at the time the answer arrives (#503). Without a press (a request started by other code)
// the values at the arrival are used. Values are compared by fingerprint (see above).
function useFreshError(m: Mutation, values: unknown, submitted: string | null): ApiError | null {
  const now = fingerprint(values);
  const [sent, setSent] = useState<{ at: number; values: string } | null>(null);
  if (m.isError && sent?.at !== m.submittedAt) setSent({ at: m.submittedAt, values: submitted ?? now });
  if (!m.isError || !m.error || sent?.at !== m.submittedAt || sent.values !== now) return null;
  return m.error instanceof ApiError ? m.error : new ApiError(m.error.message, 0);
}

// The state of one create form. problems: every mistake the form knows now. fields: the field names the form shows;
// an answer from the server about another field is shown above the buttons, never lost.
export function useCreateForm({ problems, fields, mutation, values, send }: {
  problems: Problem[]; fields: string[]; mutation: Mutation; values: unknown; send: () => void;
}) {
  const [pressed, setPressed] = useState(false);
  const [left, setLeft] = useState<ReadonlySet<string>>(new Set());
  const [submitted, setSubmitted] = useState<string | null>(null);
  const server = useFreshError(mutation, values, submitted);
  // A press on a button blurs the field that has the focus. The field's "missing" mistake must not appear then: it
  // would move the button before the mouse is released and the click would be lost (#538). The press shows every
  // mistake itself, after the click.
  const pressing = useRef(false);
  const errors: Record<string, string> = {};
  for (const p of problems) if (!p.missing || pressed || left.has(p.field)) errors[p.field] = p.message;
  let formError: string | null = null;
  if (server) {
    const message = sentence(server.message);
    if (server.field && fields.includes(server.field)) errors[server.field] ??= message;
    else formError = message;
  }
  return {
    errors, formError, problems,
    form: {
      noValidate: true as const,
      onPointerDownCapture: (e: React.PointerEvent<HTMLFormElement>) => {
        if (!(e.target as HTMLElement).closest?.("button")) return;
        pressing.current = true;
        // A press that becomes a scroll or is cancelled ends with pointercancel, not pointerup.
        const done = () => { pressing.current = false; document.removeEventListener("pointerup", done); document.removeEventListener("pointercancel", done); };
        document.addEventListener("pointerup", done);
        document.addEventListener("pointercancel", done);
      },
      onBlur: (e: React.FocusEvent<HTMLFormElement>) => {
        const f = (e.target as HTMLElement).dataset?.field;
        if (f && !pressing.current && !left.has(f)) setLeft(new Set(left).add(f));
      },
      onSubmit: (e: React.FormEvent<HTMLFormElement>) => {
        e.preventDefault();
        if (mutation.isPending) return;
        if (problems.length > 0) {
          setPressed(true);
          const form = e.currentTarget;
          requestAnimationFrame(() => form.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus());
          return;
        }
        setSubmitted(fingerprint(values));
        send();
      },
    },
  };
}

// The button of a create form. While something is missing it is drawn as an outline (dashed border, blue text on the page color: 5.17:1 in light mode, and the axe test of
// e2e/server-new.spec.ts checks both modes) and not dimmed, so the text keeps its contrast; it stays enabled and focusable: it says what
// is still to do (aria-describedby), and a press shows every mistake and moves the focus to the first one. verb: what the button does, for the sentence ("create the model").
export function SubmitBar({ label, verb, pending, problems, formError, onCancel, cancelDisabled }: {
  label: string; verb: string; pending: boolean; problems: Problem[]; formError?: string | null; onCancel?: () => void; cancelDisabled?: boolean;
}) {
  const id = useId();
  const todo = problems.length > 0;
  return (
    <div className="space-y-2">
      {formError && <p role="alert" className="rounded-md border border-bad p-2 text-bad" data-testid="form-error">{formError}</p>}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" className="w-auto border border-transparent data-[incomplete]:border-dashed data-[incomplete]:border-accent-text data-[incomplete]:bg-surface data-[incomplete]:text-accent-text data-[incomplete]:hover:bg-hover data-[incomplete]:hover:opacity-100" disabled={pending} data-incomplete={todo || undefined} aria-describedby={todo ? id : undefined}>{label}</Button>
        {onCancel && <Button type="button" variant="outline" className="w-auto" disabled={cancelDisabled} onClick={onCancel}>Cancel</Button>}
      </div>
      {todo && <p id={id} className="text-small text-muted" data-testid="still-to-do">To {verb}, still to do: {listLabels(problems)}.</p>}
    </div>
  );
}
