/**
 * Images in a message: attached in the composer, sent to a model that accepts
 * them, shown in the transcript, and put back in the box by a rewind. A model
 * without image input refuses them, and the model dialog is where that is
 * turned on. The transcript's image row is compared pixel for pixel once.
 */

import { expect, test } from "../fixtures.ts";

/** screenshot is a 48 by 32 PNG, teal on the left and orange on the right. */
const screenshot = {
  name: "screenshot.png",
  mimeType: "image/png",
  buffer: Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAADAAAAAgCAIAAADbtmxLAAAANklEQVR42u3OQQ0AMAgEsJODTKRM4iRggvBqUgFNulf8VysiJCQkJCQkJCQkJCQkJCQkJHQZGhqeKHm+FEXCAAAAAElFTkSuQmCC",
    "base64",
  ),
};

test("a message carries images to a model that accepts them", async ({ open, expectShot }) => {
  const eika = await open({ scenario: "agent-images" });
  const session = eika.page.getByRole("region", { name: "Session" });
  await eika.page.getByLabel("Images to attach").setInputFiles([screenshot, screenshot]);
  const attached = session.getByRole("list", { name: "Images to send" });
  await expect(attached.getByRole("listitem")).toHaveCount(2);
  await eika.click("role=button[name='Remove screenshot.png'] >> nth=1");
  await expect(attached.getByRole("listitem")).toHaveCount(1);

  await eika.page.getByLabel("Message", { exact: true }).fill("What colours are these?");
  await eika.press("Enter");
  await expect(attached).toBeHidden();
  const sent = session.getByRole("article").filter({ hasText: "What colours are these?" });
  const opener = sent.getByRole("button", { name: "Open image 1, 48×32" });

  // Opened while the turn streams, the image stays open when the turn ends
  // and its stored entry takes the place of the live row.
  await opener.click();
  const dialog = eika.page.getByRole("dialog", { name: "Image 1 of 1" });
  await expect(dialog.getByRole("img", { name: "Attached image 1" })).toBeVisible();
  // The dialog hides the rest of the page from roles; the status bar's
  // state is still text on it.
  await expect(session.getByText("done", { exact: true })).toBeVisible();
  await eika.settle();
  await expect(dialog).toBeVisible();
  await eika.press("Escape");
  await expect(session.getByText("The left half is teal").first()).toBeVisible();
  await expectShot(eika, "images-sent", "role=region[name='Session'] >> role=article >> nth=-2");

  // Rewinding to the message puts its image back beside its text.
  await sent.hover();
  await eika.page
    .getByRole("button", { name: "Rewind the conversation to this message and edit it" })
    .last()
    .click();
  await expect(eika.page.getByLabel("Message", { exact: true })).toHaveValue(
    "What colours are these?",
  );
  await expect(attached.getByRole("listitem")).toHaveCount(1);
});

test("a model without image input refuses images", async ({ open }) => {
  const eika = await open({ scenario: "workbench" });
  await expect(eika.page.getByRole("button", { name: "Attach images" })).toBeDisabled();
  // A paste or a drop still reaches the composer, which says why it refused.
  await eika.page.getByLabel("Images to attach").setInputFiles(screenshot);
  await expect(eika.page.getByRole("alert")).toContainText(
    "Could not attach screenshot.png: gpt-5 does not accept images",
  );
  await expect(eika.page.getByRole("list", { name: "Images to send" })).toBeHidden();
});

test("a remote image in the answer loads only from a host the index knows", async ({ open }) => {
  const eika = await open({ scenario: "agent-remote-images" });
  const requested: string[] = [];
  await eika.page.route("https://*.example/**", (route) => {
    requested.push(new URL(route.request().url()).host);
    return route.fulfill({ status: 200, contentType: "image/png", body: screenshot.buffer });
  });
  await eika.page.getByLabel("Message", { exact: true }).fill("Show me");
  await eika.press("Enter");
  const session = eika.page.getByRole("region", { name: "Session" });
  await expect(session.getByRole("img", { name: "chart" })).toBeVisible();
  // The made-up URL is a link that names its host, and was never requested.
  await expect(session.getByRole("link", { name: "pixel (collector.example)" })).toBeVisible();
  await eika.settle();
  expect(requested).not.toContain("collector.example");
});
