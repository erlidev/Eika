// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";

import { ImageSession, RemoteImage, remoteHost } from "@/components/RemoteImage";

const sources = vi.hoisted(() => ({ source: "model" }));
vi.mock("@/api/routes", () => ({
  getImageSources: (_id: string, hosts: string[]) =>
    Promise.resolve({ session_id: "s1", sources: { [hosts[0] ?? ""]: sources.source } }),
}));

async function show(src: string, source: string): Promise<HTMLElement> {
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  sources.source = source;
  const container = document.createElement("div");
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    createRoot(container).render(
      <QueryClientProvider client={client}>
        <ImageSession value="s1">
          <RemoteImage src={src} alt="chart" />
        </ImageSession>
      </QueryClientProvider>,
    );
    await Promise.resolve();
  });
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
  return container;
}

it("shows a link, not an image, for a host the model made up", async () => {
  const container = await show("https://m.example/a.png?d=secret", "model");
  expect(container.querySelector("img")).toBeNull();
  expect(container.querySelector("a")?.textContent).toBe("chart (m.example)");
});

it("loads an image from a host the user, a search or content named", async () => {
  for (const source of ["user", "search", "content"]) {
    const container = await show(`https://${source}.example/a.png`, source);
    expect(container.querySelector("img")?.getAttribute("src")).toBe(
      `https://${source}.example/a.png`,
    );
  }
});

it("finds the host a URL reaches, and none for a local or unsafe one", () => {
  expect(remoteHost("//x.example/a.png")).toBe("x.example");
  expect(remoteHost("/local.png")).toBeUndefined();
  expect(remoteHost("javascript:alert(1)")).toBeUndefined();
});
