/**
 * An image in model output. Showing a remote image sends a request, and a URL
 * the model composed can carry data out in it, so the page loads one only when
 * its host's source in the session's destination index is `user`, `search` or
 * `content`: a host the user typed, a search result named, or ingested content
 * named. Anything else is shown as a link that names its host.
 */

import { useQuery } from "@tanstack/react-query";
import { createContext, useContext } from "react";

import { queryKeys } from "@/api/keys";
import { getImageSources } from "@/api/routes";

/** ImageSession is the session whose index decides; absent, no remote image loads. */
export const ImageSession = createContext<string | undefined>(undefined);

/** loadsFrom is whether an image whose host has this source may load. */
export function loadsFrom(source: string | undefined): boolean {
  return source === "user" || source === "search" || source === "content";
}

/** remoteHost is the host an image URL reaches, or undefined for a URL that reaches none. */
export function remoteHost(src: string): string | undefined {
  try {
    const url = new URL(src, "https://relative.invalid");
    if (url.protocol !== "http:" && url.protocol !== "https:") return undefined;
    // A relative URL resolves to the placeholder: it is the app's own origin.
    return url.hostname === "relative.invalid" && !/^(https?:)?\/\//i.test(src.trim())
      ? undefined
      : url.hostname;
  } catch {
    return undefined;
  }
}

type RemoteImageProps = { src?: string; alt?: string; title?: string };

export function RemoteImage({ src, alt, title }: RemoteImageProps) {
  const session = useContext(ImageSession);
  const host = src === undefined ? undefined : remoteHost(src);
  const source = useQuery({
    queryKey: queryKeys.imageSource(session ?? "", host ?? ""),
    queryFn: async ({ signal }) => {
      const got = await getImageSources(session ?? "", [host ?? ""], signal);
      return got.sources[host ?? ""] ?? "model";
    },
    enabled: session !== undefined && host !== undefined,
    staleTime: 30_000,
  });

  if (src === undefined || src === "") return null;
  if (src.startsWith("data:image/")) return <img src={src} alt={alt} title={title} />;
  if (host !== undefined && loadsFrom(source.data)) {
    return <img src={src} alt={alt} title={title} referrerPolicy="no-referrer" loading="lazy" />;
  }
  if (host === undefined) {
    // Not a request to anywhere we can name: show the text, not a link.
    return <span>{alt === undefined || alt === "" ? "image" : alt}</span>;
  }
  return (
    <a href={src} target="_blank" rel="noopener noreferrer nofollow">
      {alt === undefined || alt === "" ? "image" : alt} ({host})
    </a>
  );
}
