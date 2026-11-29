/**
 * The syntax highlighter, loaded the first time code with a named language is
 * on screen. Its grammars are about a fifth of the app's script and most
 * visits show none, so they come in their own chunk. Until they arrive code is
 * plain, and every user of the highlighter re-renders when they do.
 */

import { useEffect, useSyncExternalStore } from "react";
import type { highlighter } from "@/lib/highlighter";

/** Highlighting is the loaded highlighter: lowlight for the composer's mirror, the plugin for rendered markdown. */
export type Highlighting = typeof highlighter;

let loaded: Highlighting | undefined;
let loading: Promise<Highlighting> | undefined;
const listeners = new Set<() => void>();

/**
 * loadHighlighting fetches the highlighter once. A fetch that fails is tried
 * again on the next call, and until one succeeds code stays plain.
 */
export function loadHighlighting(): Promise<Highlighting> {
  loading ??= import("@/lib/highlighter").then(
    (module) => {
      loaded = module.highlighter;
      listeners.forEach((listener) => {
        listener();
      });
      return loaded;
    },
    (err: unknown) => {
      loading = undefined;
      throw err;
    },
  );
  return loading;
}

/** highlighting is the highlighter if it has loaded. */
export function highlighting(): Highlighting | undefined {
  return loaded;
}

/**
 * useHighlighting returns the highlighter once it has loaded. `wanted` is
 * whether the caller has code to highlight, which is what starts the load.
 */
export function useHighlighting(wanted: boolean): Highlighting | undefined {
  useEffect(() => {
    // A failed load leaves the code plain; the next render that wants it tries again.
    if (wanted) loadHighlighting().catch(() => undefined);
  }, [wanted]);
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    highlighting,
    highlighting,
  );
}

/** hasFencedLanguage is whether markdown has a fenced block that names a language. */
export function hasFencedLanguage(source: string): boolean {
  return /^ {0,3}(?:`{3,}|~{3,})[ \t]*[^\s`~]/m.test(source);
}
