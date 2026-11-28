/**
 * The highlighter itself, which `highlighting.ts` loads on demand. It is its
 * own module so that the grammars it imports land in one chunk of their own.
 */

import { common, createLowlight } from "lowlight";
import rehypeHighlight from "rehype-highlight";

/** highlighter is lowlight over the common grammars, and the markdown plugin. */
export const highlighter = { lowlight: createLowlight(common), rehypeHighlight };
