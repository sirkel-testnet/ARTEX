export const mentionKinds = [
  { kind: "finding", label: "Finding", alias: "finding", legacyLabel: "Vulnerability" },
  { kind: "asset", label: "Asset", alias: "asset", legacyLabel: "Asset" },
  { kind: "company", label: "Company", alias: "company", legacyLabel: "Enterprise" },
  { kind: "endpoint", label: "Endpoint", alias: "api", legacyLabel: "Interface" },
  { kind: "ip", label: "IP", alias: "ip", legacyLabel: "IP" },
  { kind: "app", label: "Application", alias: "app", legacyLabel: "Application" },
  { kind: "root_domain", label: "Domain", alias: "domain", legacyLabel: "Domain" },
  { kind: "subdomain", label: "Subdomain", alias: "subdomain", legacyLabel: "Subdomain" },
  { kind: "service", label: "Service", alias: "service", legacyLabel: "Service" },
] as const;

export type MentionKind = (typeof mentionKinds)[number]["kind"];
export interface ChatMention {
  kind: MentionKind;
  id: number;
  label: string;
  description: string;
}

export function activeMention(value: string, caret: number) {
  const before = value.slice(0, caret);
  const start = before.lastIndexOf("@");
  if (start < 0 || (start > 0 && /[\w.+/-]/.test(before[start - 1]))) return null;
  const query = before.slice(start + 1);
  if (/[[\]\r\n@]/.test(query) || query.length > 220) return null;
  return { start, end: caret, query };
}

export function mentionSearch(query: string) {
  const text = query.trimStart().toLowerCase();
  for (const item of mentionKinds) {
    for (const alias of [item.label.toLowerCase(), item.alias, item.legacyLabel.toLowerCase()]) {
      if (text === alias || text.startsWith(`${alias} `) || (/[^a-z]/.test(alias) && text.startsWith(alias))) {
        return { kind: item.kind, query: query.trimStart().slice(alias.length).trim(), categories: [] };
      }
    }
  }
  const categories = mentionKinds.filter(
    (item) =>
      item.label.toLowerCase().startsWith(text) ||
      item.alias.startsWith(text) ||
      item.legacyLabel.toLowerCase().startsWith(text),
  );
  return { kind: "" as const, query: query.trim(), categories };
}

export function mentionToken(item: ChatMention) {
  const kind = mentionKinds.find((entry) => entry.kind === item.kind)?.label ?? "Asset";
  const label = item.label
    .replace(/[\[\]]/g, (char) => (char === "[" ? "(" : ")"))
    .replace(/[\r\n\t ]+/g, " ")
    .slice(0, 100);
  return `@[${kind}#${item.id} ${label}]`;
}

export function selectedMentions(value: string) {
  const labels = mentionKinds.map((item) => item.label).join("|");
  const legacyLabels = mentionKinds.map((item) => item.legacyLabel).join("|");
  const pattern = new RegExp(`@\\[(${labels}|${legacyLabels})#([0-9]+)(?: ([^\\]\\r\\n]*))?\\]`, "g");
  return [...value.matchAll(pattern)].map((match) => {
    const kind = mentionKinds.find((item) => item.label === match[1] || item.legacyLabel === match[1]);
    const label = kind?.label ?? match[1];
    return {
      token: match[0],
      label: `${label} #${match[2]}${match[3] ? ` · ${match[3]}` : ""}`,
      start: match.index,
    };
  });
}
