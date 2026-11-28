import { describe, expect, it } from "vitest";

import { splitBlocks } from "@/lib/markdownBlocks";

describe("splitBlocks", () => {
  const cases = [
    { name: "one paragraph is the open tail", in: "one\ntwo", out: ["one\ntwo"] },
    { name: "a blank line alone settles nothing", in: "one\n\n", out: ["one\n\n"] },
    { name: "a new paragraph settles the one before", in: "one\n\ntwo", out: ["one\n\n", "two"] },
    {
      name: "a list continues across blank lines",
      in: "intro\n\n- a\n\n- b\n\n  more\n\nafter",
      out: ["intro\n\n- a\n\n- b\n\n  more\n\n", "after"],
    },
    {
      name: "blank lines inside a fence do not cut",
      in: "```go\na\n\nb\n\n```\n\nafter",
      out: ["```go\na\n\nb\n\n```\n\n", "after"],
    },
    {
      name: "an unclosed fence is all tail",
      in: "text\n\n```go\na\n\nb\n\nc",
      out: ["text\n\n", "```go\na\n\nb\n\nc"],
    },
  ];
  for (const c of cases) {
    it(c.name, () => {
      const blocks = splitBlocks(c.in);
      expect(blocks).toEqual(c.out);
      expect(blocks.join("")).toBe(c.in);
    });
  }
});
