// Adapted from paseo-plugin-genui / bb-plugin-genui (Apache-2.0 License).
// Pure TypeScript UI spec compiler & evaluator: no eval, no host globals.

import type { Program } from "./ast";
import { LIMITS } from "./catalog";
import { DiagnosticList } from "./diagnostics";
import { tokenize } from "./lexer";
import { parse } from "./parser";
import type { Diagnostic } from "./types";
import { validate } from "./validate";

export type { Program } from "./ast";
export { evaluate, initialState } from "./evaluate";
export { formMessage } from "./form";
export { compileStreaming } from "./streaming";
export type { Action, Binding, Diagnostic, Scalar, UiNode, UiState, Value } from "./types";
export type { ComponentName } from "./catalog";

export function compile(source: string): { program: Program | null; diagnostics: Diagnostic[] } {
  const diagnostics = new DiagnosticList();
  if (source.length > LIMITS.sourceChars) {
    diagnostics.report(
      { line: 1, column: 1 },
      `the spec has ${source.length} characters; the limit is ${LIMITS.sourceChars}`,
    );
    return { program: null, diagnostics: diagnostics.items };
  }
  const statements = parse(tokenize(source, diagnostics), diagnostics);
  const program = diagnostics.hasErrors ? null : validate(statements, diagnostics);
  const sorted = [...diagnostics.items].sort((a, b) => a.line - b.line || a.column - b.column);
  return { program: diagnostics.hasErrors ? null : program, diagnostics: sorted };
}

export function formatDiagnostics(diagnostics: readonly Diagnostic[]): string {
  return diagnostics.map((d) => `${d.line}:${d.column} ${d.severity}: ${d.message}`).join("\n");
}
