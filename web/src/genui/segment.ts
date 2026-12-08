// Splits assistant text into regular Markdown segments and ```ui fenced blocks.
// Supports both complete and actively streaming messages.

export type MessageSegment =
  | { readonly kind: "text"; readonly text: string }
  | {
      readonly kind: "ui";
      readonly code: string;
      readonly complete: boolean;
      readonly fenceIndex: number;
    };

interface FenceSpan {
  readonly open: number;
  readonly close: number;
  readonly language: string;
  readonly body: string;
  readonly closed: boolean;
}

function findFences(lines: readonly string[]): FenceSpan[] {
  const out: FenceSpan[] = [];
  let i = 0;
  while (i < lines.length) {
    const m = /^(\s*)(`{3,}|~{3,})([^\r\n]*)$/.exec(lines[i]);
    if (!m) {
      i++;
      continue;
    }
    const markerChar = m[2][0];
    const markerLen = m[2].length;
    const lang = m[3].trim().split(/\s+/)[0]?.toLowerCase() ?? "";
    const open = i;
    i++;
    let closed = false;
    let close = lines.length - 1;
    const bodyLines: string[] = [];
    while (i < lines.length) {
      const closeMatch = new RegExp(`^\\s*${markerChar}{${markerLen},}\\s*$`).exec(lines[i]);
      if (closeMatch) {
        closed = true;
        close = i;
        i++;
        break;
      }
      bodyLines.push(lines[i]);
      i++;
    }
    out.push({
      open,
      close,
      language: lang,
      body: bodyLines.join("\n"),
      closed,
    });
  }
  return out;
}

export function segmentMessage(text: string): MessageSegment[] {
  if (!text) return [];
  const lines = text.replace(/\r\n/g, "\n").split("\n");
  const uiFences = findFences(lines).filter((f) => f.language === "ui");
  if (uiFences.length === 0) {
    return [{ kind: "text", text }];
  }

  const segments: MessageSegment[] = [];
  let cursor = 0;
  let fenceIndex = 0;
  for (const fence of uiFences) {
    if (fence.open > cursor) {
      const prose = lines.slice(cursor, fence.open).join("\n").trim();
      if (prose !== "") segments.push({ kind: "text", text: prose });
    }
    segments.push({
      kind: "ui",
      code: fence.body,
      complete: fence.closed,
      fenceIndex: fenceIndex++,
    });
    cursor = fence.close + 1;
  }
  if (cursor < lines.length) {
    const tail = lines.slice(cursor).join("\n").trim();
    if (tail !== "") segments.push({ kind: "text", text: tail });
  }
  return segments;
}
