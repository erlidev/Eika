const fence = /^ {0,3}(`{3,}|~{3,})/;
const listMarker = /^(?:[-*+]|\d{1,9}[.)])(?:[ \t]|$)/;

/**
 * splitBlocks cuts markdown source into the top-level blocks that are settled:
 * nothing written after a block can change how it renders. The last string is
 * the open tail, which may still grow. Joined back together the strings are
 * the source, so a message that is split renders as the whole would.
 *
 * It cuts only at a blank line outside a fenced block, and only when the next
 * line starts at the margin and is not a list item. A line that is indented,
 * or an item, can continue a list across the blank line, so the cut waits for
 * a line that cannot. A construct that spans blocks, such as a link reference
 * defined after its use, is the one thing a cut can show differently, which is
 * why only text that is still streaming is split.
 */
export function splitBlocks(source: string): string[] {
  const blocks: string[] = [];
  let start = 0;
  let open: { char: string; length: number } | undefined;
  let afterBlank = false;
  let offset = 0;
  for (const line of source.split("\n")) {
    const lineStart = offset;
    offset += line.length + 1;
    const marker = fence.exec(line)?.[1];
    if (open !== undefined) {
      if (marker?.[0] === open.char && marker.length >= open.length && line.trim() === marker) {
        open = undefined;
      }
      continue;
    }
    if (line.trim() === "") {
      afterBlank = true;
      continue;
    }
    if (afterBlank && !/^[ \t]/.test(line) && !listMarker.test(line)) {
      blocks.push(source.slice(start, lineStart));
      start = lineStart;
    }
    afterBlank = false;
    if (marker !== undefined) open = { char: marker[0] ?? "`", length: marker.length };
  }
  blocks.push(source.slice(start));
  return blocks;
}
