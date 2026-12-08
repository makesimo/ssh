// Minimal data-helper module for SSH Gateway GenUI core (Apache-2.0 License).
// Local/remote filesystem Load() is intentionally disabled in the browser UI.

import type { Expr } from "./ast";
import type { Value } from "./types";

export interface DataRequest {
  readonly path: string;
  readonly raw: boolean;
}

export type LoadedData =
  | { readonly ok: true; readonly value: Value }
  | { readonly ok: false; readonly error: string };

export const MAX_SNIPPET_LINES = 200;

export function dataKey(req: DataRequest): string {
  return `${req.raw ? "raw:" : "parsed:"}${req.path}`;
}

export function loadPath(arg: Expr): string | null {
  if (arg.type === "literal" && typeof arg.value === "string") return arg.value;
  return null;
}

export function languageOf(path: string): string {
  const ext = path.split(".").pop()?.toLowerCase() ?? "";
  switch (ext) {
    case "ts":
    case "tsx":
      return "typescript";
    case "js":
    case "mjs":
    case "cjs":
      return "javascript";
    case "go":
      return "go";
    case "py":
      return "python";
    case "sh":
    case "bash":
      return "bash";
    case "yml":
    case "yaml":
      return "yaml";
    case "json":
      return "json";
    case "conf":
    case "ini":
    case "toml":
      return "ini";
    default:
      return ext;
  }
}

export function snippetRangeError(from: number | null, to: number | null): string | null {
  if (from !== null && (!Number.isInteger(from) || from < 1)) return "from must be a positive integer";
  if (to !== null && (!Number.isInteger(to) || to < 1)) return "to must be a positive integer";
  if (from !== null && to !== null && to < from) return "to must be >= from";
  return null;
}

export function snippetLines(
  source: string,
  from: number | null,
  to: number | null,
): { code: string | null; error: string | null } {
  const lines = source.replace(/\r\n/g, "\n").split("\n");
  const start = Math.max(1, from ?? 1);
  const end = Math.min(lines.length, to ?? Math.min(lines.length, start + MAX_SNIPPET_LINES - 1));
  return { code: lines.slice(start - 1, end).join("\n"), error: null };
}
