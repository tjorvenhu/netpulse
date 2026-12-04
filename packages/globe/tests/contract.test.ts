import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import type * as Api from "../../api-client/src/types";
import { FALLBACK_THEME, parseColor, THEME_TOKENS, type Rgba } from "../src/core/theme";
import type { CellActivity, GlobeData } from "../src/types";

// Type level: the copies in src/types.ts must accept what the API client
// returns. `pnpm typecheck` fails here when the contract drifts.
export const acceptsApiData = (data: Api.GlobeData): GlobeData => data;
type CellActivityEvent = Extract<Api.StreamEvent, { event: "cell_activity" }>["data"][number];
export const acceptsActivity = (event: CellActivityEvent): CellActivity => event;

const tokensFile = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../ui/src/tokens.css");

function readTokens(): Map<string, string> {
  const css = readFileSync(tokensFile, "utf8");
  const tokens = new Map<string, string>();
  // The first definition is the default theme.
  for (const match of css.matchAll(/(--np-[a-z0-9-]+)\s*:\s*([^;]+);/g)) {
    if (!tokens.has(match[1]!)) tokens.set(match[1]!, match[2]!.trim());
  }
  return tokens;
}

const close = (actual: Rgba, expected: Rgba): void => {
  actual.forEach((channel, index) => expect(channel).toBeCloseTo(expected[index]!, 3));
};

describe("fallback colors", () => {
  const tokens = readTokens();
  const token = (name: string): Rgba => {
    const raw = tokens.get(name);
    expect(raw, `${name} in tokens.css`).toBeDefined();
    const color = parseColor(raw!);
    expect(color, `${name}: ${raw}`).not.toBeNull();
    return color!;
  };

  it.each(Object.entries(THEME_TOKENS))("%s mirrors %s", (key, name) => {
    close(FALLBACK_THEME[key as keyof typeof THEME_TOKENS], token(name));
  });

  it("mirrors the severity colors and the sequential ramp", () => {
    for (const [level, color] of Object.entries(FALLBACK_THEME.severity)) close(color, token(`--np-sev-${level}`));
    FALLBACK_THEME.seq.forEach((color, index) => close(color, token(`--np-seq-${index + 1}`)));
  });
});
