"use client";

// Shared piece of LLM retry config: the "count + interval" for each of the five retry layers.
//
// Five layers from inner to outer: connection setup (SDK) → empty response (SDK) → same-provider safety window → polling circuit breaker → intent rerun.
// The first three layers follow the endpoint, so each model config can override global defaults; the last two are process-level, with only one global copy.
//
// All inputs follow the same "leave blank = not configured" semantics, consistent with backend db.RetryRule:
//   Count   empty/0 = use built-in default | -1 = disable retry at this layer | >0 = use this count
//   Interval   empty/0 = use this layer's original exponential backoff | >0 = use this fixed millisecond interval

import * as React from "react";

import { Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import type { LLMRetryOverride, LLMRetryPolicy, LLMRetryRule } from "@/lib/types";

export const ZERO_RULE: LLMRetryRule = { attempts: 0, interval_ms: 0 };
export const ZERO_OVERRIDE: LLMRetryOverride = {
  connect: ZERO_RULE,
  empty: ZERO_RULE,
  stream: ZERO_RULE,
};
const ZERO_POLICY: LLMRetryPolicy = {
  ...ZERO_OVERRIDE,
  breaker: ZERO_RULE,
  intent: ZERO_RULE,
};

type LayerMeta = {
  title: string;
  /** Where this retry layer occurs and who executes it */
  where: string;
  /** What kind of errors reach this layer—down to the status code, don't make people guess */
  trigger: string;
  /** Errors that look similar but do [NOT] go through this layer, so you don't fill it in, see no response, and assume it's a bug */
  skips?: string;
  desc: string;
  attemptsLabel: string;
  /** Default value when count is blank, used as placeholder */
  defAttempts: number;
  /** Default policy when interval is blank, used as placeholder */
  defInterval: string;
  /** Meaning of entering -1 for count */
  offHint: string;
};

export const RETRY_LAYERS = {
  connect: {
    title: "Connection retry",
    where: "SDK · before a 200 is received",
    trigger:
      "Can't connect or no 200 yet: connection reset / read-write timeout / DNS failure and other network-layer errors, plus HTTP 408, 429, 500, 502, 503, 504.",
    skips:
      "All other status codes (400 / 401 / 403 / 404 / 413 / 422, etc.) are deterministic rejections — resending fails the same way, so they're raised immediately.",
    desc: "Resends the same request as-is. Once the stream has started (200 already received), a mid-stream disconnect is no longer this layer's concern.",
    attemptsLabel: "Retry attempts",
    defAttempts: 3,
    defInterval: "0.5s->1s->2s exponential (capped at 8s)",
    offHint: "-1 = never retry; fail immediately",
  },
  empty: {
    title: "Empty-response retry",
    where: "SDK · openai format only",
    trigger:
      "HTTP 200 with a normal stop finish_reason, but the whole response has no content block at all — gateway empty frames, dropped thinking-field frames, or a sampling hiccup all look like this.",
    skips:
      "Truncation by max_tokens with no content doesn't count (that's fixed by raising the output cap; resending just hits it again).",
    desc: "Resends the entire prompt, so it's expensive on long contexts — keep the attempts low.",
    attemptsLabel: "Retry attempts",
    defAttempts: 2,
    defInterval: "0.5s->1s->2s exponential (capped at 8s)",
    offHint: "-1 = hand the empty response back as-is",
  },
  stream: {
    title: "Same-provider safe-window retry",
    where: "This project · before output is delivered",
    trigger:
      "Problems that show up after the stream is established (200 received): mid-stream disconnects, provider overload, in-stream 429 / 5xx error events — and not a single token has been handed to the caller yet.",
    skips:
      "Quota exhausted (402 / insufficient_quota, handled by polling failover), context too long (413 / context length, handled by compaction), and deterministic 400 / 401 / 403 / 404 / 422 rejections are never retried.",
    desc: "Replays the same request on the same profile. Since no output has been delivered yet, replaying won't duplicate model output or tool execution.",
    attemptsLabel: "Retry attempts",
    defAttempts: 2,
    defInterval: "0.5s->1s exponential (capped at 4s)",
    offHint: "-1 = hand a broken stream straight to the outer intent rerun",
  },
  breaker: {
    title: "Polling circuit breaker",
    where: "This project · process-wide, one global copy",
    trigger:
      "Trips when transient failures (429, 5xx, network errors) accumulate to the threshold; deterministic failures like insufficient balance (402), invalid keys (401 / 403), or missing models (404) ignore the threshold and trip on the first occurrence.",
    skips: "A single success resets the count, so a flaky profile won't slowly accumulate toward a trip.",
    desc: "After tripping, the profile enters cooldown and polling skips it until cooldown ends. State is persisted, so restarts don't lose it.",
    attemptsLabel: "Consecutive failures to trip",
    defAttempts: 3,
    defInterval: "1min->5min->30min ladder",
    offHint: "-1 = transient failures never trip (deterministic failures still do)",
  },
  intent: {
    title: "Intent rerun",
    where: "This project · process-wide, one global copy",
    trigger:
      "Nothing above caught it: the worker ended with model_error — inner retries exhausted, or the stream broke after output had already started streaming (replaying is unsafe then; the whole thing must start over).",
    skips:
      "Quota exhaustion is already handled by polling failover and isn't rerun here; when the task is paused / terminated / wrapping up, it yields immediately instead of occupying backoff time.",
    desc: "Runs the whole intent from the top. It's the outermost layer, so one rerun multiplies the inner layers' attempts all over again.",
    attemptsLabel: "Rerun attempts",
    defAttempts: 2,
    defInterval: "fixed 3s",
    offHint: "-1 = no rerun; the intent is marked blocked directly",
  },
} satisfies Record<string, LayerMeta>;

type LayerKey = keyof typeof RETRY_LAYERS;

/** Human-readable milliseconds, only for echoing next to the input box to avoid counting zeros. */
function humanMs(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${Number((ms / 1000).toFixed(2))}s`;
  return `${Number((ms / 60_000).toFixed(2))}min`;
}

/** Controlled numeric input: empty string ↔ 0, intermediate states ("-", "1e") stay local as-is without bothering the parent. */
function NumField({
  id,
  value,
  onChange,
  placeholder,
  min,
}: {
  id: string;
  value: number;
  onChange: (n: number) => void;
  placeholder: string;
  min: number;
}) {
  const [text, setText] = React.useState(value === 0 ? "" : String(value));
  // Follow along when the parent switches to a whole new set of values (policy loaded, config switched); this path isn't reached when typing yourself,
  // Because at that point value already equals the result after parsing the local text.
  React.useEffect(() => {
    const incoming = value === 0 ? "" : String(value);
    setText((cur) => (Number(cur || 0) === value ? cur : incoming));
  }, [value]);
  return (
    <Input
      id={id}
      type="number"
      min={min}
      className="w-28 shrink-0"
      value={text}
      placeholder={placeholder}
      onChange={(e) => {
        setText(e.target.value);
        const n = Number(e.target.value);
        onChange(e.target.value.trim() === "" || !Number.isFinite(n) ? 0 : Math.trunc(n));
      }}
    />
  );
}

/** Two knobs for one retry layer. idPrefix preserves the label's htmlFor when it appears multiple times on the same page. */
export function RetryRuleFields({
  layer,
  idPrefix,
  value,
  onChange,
  compact,
}: {
  layer: LayerKey;
  idPrefix: string;
  value: LLMRetryRule;
  onChange: (r: LLMRetryRule) => void;
  /** true = compact version in the config drawer: omits the expanded explanation, keeping only the line "which errors reach this layer" */
  compact?: boolean;
}) {
  const meta = RETRY_LAYERS[layer];
  const human = humanMs(value.interval_ms);
  return (
    <div className={compact ? "grid gap-2" : "grid gap-3 rounded-lg border p-3"}>
      <div className="grid gap-0.5">
        <div className="flex flex-wrap items-baseline gap-2">
          <Label className="text-sm">{meta.title}</Label>
          <span className="text-muted-foreground text-xs">{meta.where}</span>
        </div>
        {/* Which errors reach this layer, down to status codes — if you set the knob but see no effect, the error likely never lands in this layer. */}
        <p className="text-muted-foreground text-xs">
          <span className="font-medium text-foreground">Triggers</span>: {meta.trigger}
        </p>
        {!compact && meta.skips && (
          <p className="text-muted-foreground text-xs">
            <span className="font-medium text-foreground">Not covered</span>: {meta.skips}
          </p>
        )}
        {!compact && <p className="text-muted-foreground text-xs">{meta.desc}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-n`} className="text-muted-foreground text-xs">
            {meta.attemptsLabel}
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-n`}
            min={-1}
            value={value.attempts}
            placeholder={`Default ${meta.defAttempts}`}
            onChange={(n) => onChange({ ...value, attempts: n })}
          />
        </div>
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-ms`} className="text-muted-foreground text-xs">
            Interval ms
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-ms`}
            min={0}
            value={value.interval_ms}
            placeholder="Default backoff"
            onChange={(n) => onChange({ ...value, interval_ms: n })}
          />
          <span className="text-muted-foreground text-xs">{human ? `Fixed ${human}` : meta.defInterval}</span>
        </div>
      </div>
      {!compact && <p className="text-muted-foreground text-xs">Leave empty = use default; {meta.offHint}.</p>}
    </div>
  );
}

/** The three layers of overrides in the model configuration drawer (the three that follow the endpoint). */
export function ProfileRetryFields({
  value,
  onChange,
}: {
  value: LLMRetryOverride;
  onChange: (o: LLMRetryOverride) => void;
}) {
  return (
    <div className="grid gap-3 rounded-lg border p-3">
      <div className="grid gap-0.5">
        <Label className="text-sm">Retry overrides</Label>
        <p className="text-muted-foreground text-xs">
          Applies only to this profile, overriding the global defaults in "Retry & Backoff". Empty field = follow
          global; attempts of -1 = disable that layer; a filled interval replaces exponential backoff with a fixed
          interval. Circuit breaking and intent rerun are process-wide and can only be tuned on the global page.
        </p>
      </div>
      {(["connect", "empty", "stream"] as const).map((k) => (
        <div key={k} className="border-t pt-3 first:border-t-0 first:pt-0">
          <RetryRuleFields
            compact
            layer={k}
            idPrefix="pf"
            value={value[k]}
            onChange={(r) => onChange({ ...value, [k]: r })}
          />
        </div>
      ))}
    </div>
  );
}

/** "Retry and Backoff" tab: global defaults for the five layers. */
export function RetryPolicyPanel() {
  const [policy, setPolicy] = React.useState<LLMRetryPolicy>(ZERO_POLICY);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const p = await api.llmRetryPolicy();
      setPolicy({ ...ZERO_POLICY, ...p });
    } catch (e) {
      toast.error(`Failed to load retry policy: ${(e as Error).message}`);
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function save() {
    if (saving) return;
    setSaving(true);
    try {
      // The backend clamps out-of-range values back into the range and returns them; refresh directly with the returned value, so what you see is what is saved.
      const saved = await api.saveLLMRetryPolicy(policy);
      setPolicy({ ...ZERO_POLICY, ...saved });
      toast.success("Saved — takes effect immediately (the in-flight call still uses the old parameters)");
    } catch (e) {
      toast.error(`Failed to save: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  const set = (k: LayerKey) => (r: LLMRetryRule) => setPolicy((p) => ({ ...p, [k]: r }));

  if (loading) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-dashed p-10 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> Loading retry policy…
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      <div className="rounded-lg border bg-muted/30 p-3 text-muted-foreground text-xs leading-relaxed">
        A failed model call passes through five retry layers in order, inside out:
        <span className="text-foreground">
          {" "}
          Connect → Empty response → Same-provider safe window → Polling circuit breaker → Intent rerun
        </span>
        . Inner layers must be exhausted before the outer ones kick in, so the attempts{" "}
        <span className="text-foreground">multiply</span>— maxing out every layer can burn dozens of requests on a
        single blip. Leaving everything empty keeps the current defaults, identical to behavior before this page
        existed. The first three layers can be overridden per model profile.
      </div>

      <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {(Object.keys(RETRY_LAYERS) as LayerKey[]).map((k) => (
          <RetryRuleFields key={k} layer={k} idPrefix="gl" value={policy[k]} onChange={set(k)} />
        ))}
      </div>

      <div className="flex gap-2">
        <Button onClick={save} disabled={saving}>
          {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
          Save
        </Button>
        <Button variant="outline" onClick={() => setPolicy(ZERO_POLICY)} disabled={saving}>
          Restore all defaults
        </Button>
      </div>
    </div>
  );
}
