import { describe, expect, it } from "vitest";
import css from "./style.css?raw";

const MIN_CONTRAST = 4.5;
const DARK_ROOT = /@media \(prefers-color-scheme: dark\) \{\s*:root \{([^}]*)\}\s*\}/;
const LIGHT_ROOT = /^:root \{([^}]*)\}/m;

function tokens(pattern: RegExp): Map<string, string> {
  const block = pattern.exec(css)?.[1] ?? "";
  return new Map(
    [...block.matchAll(/--([\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2]]),
  );
}

function luminance(hex: string): number {
  expect(hex).toMatch(/^#[0-9a-f]{6}$/);
  const [r, g, b] = [1, 3, 5].map((at) => {
    const c = Number.parseInt(hex.slice(at, at + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [low, high] = [luminance(a), luminance(b)].sort((x, y) => x - y);
  return (high + 0.05) / (low + 0.05);
}

const light = tokens(LIGHT_ROOT);
const dark = tokens(DARK_ROOT);

const pairs = [
  ...["bg", "surface", "surface-muted", "surface-hover", "accent-soft"].flatMap(
    (bg) => [
      ["text", bg],
      ["text-muted", bg],
    ],
  ),
  ["text", "warn"],
  ["text", "error"],
  ["text", "match"],
  ["accent", "surface"],
  ["on-accent", "accent"],
];

describe("配色のトークン", () => {
  it("色と影はライトとダークの両方で定義される", () => {
    const themed = (t: Map<string, string>) =>
      [...t.keys()].filter((k) => /^(color|shadow)-/.test(k)).sort();
    expect(themed(light)).toContain("color-bg");
    expect(themed(dark)).toEqual(themed(light));
    expect(dark.get("color-bg")).not.toBe(light.get("color-bg"));
    expect(light.get("color-bg")).not.toBe("#ffffff");
  });

  it.each([
    ["ライト", light],
    ["ダーク", dark],
  ])("%sの文字と背景のコントラストは 4.5:1 以上", (_name, theme) => {
    for (const [fg, bg] of pairs) {
      const ratio = contrast(
        theme.get(`color-${fg}`) ?? "",
        theme.get(`color-${bg}`) ?? "",
      );
      expect(ratio, `${fg} / ${bg}`).toBeGreaterThanOrEqual(MIN_CONTRAST);
    }
  });

  it("画面の規則は定義済みのトークンだけを使い、色を直書きしない", () => {
    const rules = css.replace(DARK_ROOT, "").replace(LIGHT_ROOT, "");
    expect(rules).not.toMatch(/#[0-9a-f]{3,8}\b(?=[^{}]*;)|\b(?:rgb|hsl)a?\(/i);
    const used = [...css.matchAll(/var\(--([\w-]+)\)/g)].map((m) => m[1]);
    expect(used.length).toBeGreaterThan(0);
    expect(used.filter((name) => !light.has(name))).toEqual([]);
  });
});
