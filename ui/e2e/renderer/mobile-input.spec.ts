import type { CDPSession, Page } from "@playwright/test";
import { expect, test, useEnv } from "../support/harness";

// Touch input: the compose bar and one-finger scrolling, in a phone-sized
// touch context (landscape, since the sidebar is not responsive yet).
test.skip(process.platform === "win32", "needs tmux");

test.use({
  viewport: { width: 844, height: 390 },
  hasTouch: true,
  isMobile: true,
});

const env = useEnv({ homeDirs: ["proj"] });

async function openShell(page: Page, name: string): Promise<void> {
  const { url, token } = env().core.core.info;
  await page.evaluate(
    async ({ url, token, dir, name }) => {
      const ws = new WebSocket(`${url}?token=${token}`);
      await new Promise((r) => (ws.onopen = r));
      await new Promise<void>((res) => {
        ws.onmessage = (ev) => {
          if (typeof ev.data !== "string") return;
          const m = JSON.parse(ev.data);
          if (m.id === 1 && (m.type === "result" || m.type === "error")) res();
        };
        ws.send(
          JSON.stringify({
            type: "sessions.create",
            host: "local",
            dir,
            name,
            command: "shell",
            id: 1,
          }),
        );
      });
      ws.close();
    },
    { url, token, dir: env().core.home, name },
  );
  await page.getByRole("button", { name: new RegExp(`^${name}(\\s|$)`) }).tap();
  await expect(page.locator(".xterm-rows")).toBeVisible();
}

async function swipe(
  page: Page,
  cdp: CDPSession,
  x: number,
  y0: number,
  y1: number,
): Promise<void> {
  const pt = (yy: number) => [{ x, y: yy }];
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchStart",
    touchPoints: pt(y0),
  });
  const steps = 8;
  for (let i = 1; i <= steps; i++) {
    await cdp.send("Input.dispatchTouchEvent", {
      type: "touchMove",
      touchPoints: pt(y0 + ((y1 - y0) * i) / steps),
    });
    await page.waitForTimeout(16);
  }
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchEnd",
    touchPoints: [],
  });
}

test("compose bar: text + Send, key row, toggle", async ({ page }) => {
  await openShell(page, "mob-compose");
  const bar = page.getByTestId("compose-bar");
  await expect(bar).toBeVisible();
  const input = page.getByTestId("compose-input");
  await expect(input).toHaveAttribute("autocapitalize", "sentences");
  await expect(input).toHaveAttribute("enterkeyhint", "send");
  expect(
    await input.evaluate((el) => parseFloat(getComputedStyle(el).fontSize)),
  ).toBeGreaterThanOrEqual(16);

  // Send: the text and an Enter reach the shell.
  await input.fill("echo compose-$((6*7))");
  await page.getByTestId("compose-send").tap();
  await expect(page.locator(".xterm-rows")).toContainText("compose-42");
  await expect(input).toHaveValue("");
  await expect(input).toBeFocused();

  // The keyboard's Enter sends too; Shift+Enter inserts a newline.
  await input.fill("echo second-$((7*7))");
  await input.press("Enter");
  await expect(page.locator(".xterm-rows")).toContainText("second-49");
  await input.fill("a");
  await input.press("Shift+Enter");
  await expect(input).toHaveValue("a\n");
  await input.fill("");

  // Key row: ^C interrupts a running command; Up recalls history; Enter runs it.
  await input.fill("sleep 300");
  await page.getByTestId("compose-send").tap();
  // The prompt returns; macOS bash may not echo ^C. A tap can land before the
  // delayed Enter has started the command, so tap again until it does.
  await expect(async () => {
    await page.getByRole("button", { name: "Ctrl+C (interrupt)" }).tap();
    await expect(page.locator(".xterm-rows")).toContainText(
      /sleep 300\s*(\^C)?\s*\$/,
      { timeout: 2000 },
    );
  }).toPass({ timeout: 15_000 });
  await page.getByRole("button", { name: "Up", exact: true }).tap();
  await expect(page.locator(".xterm-rows")).toContainText("$ sleep 300");
  await page.getByRole("button", { name: "Ctrl+C (interrupt)" }).tap();
  await expect(input).toBeFocused();

  // The toggle hides the bar, remembers it, and the terminal refits.
  const rowsBefore = await page.locator(".xterm-rows > div").count();
  await page.getByTestId("compose-toggle").tap();
  await expect(bar).toBeHidden();
  await expect
    .poll(() => page.locator(".xterm-rows > div").count())
    .toBeGreaterThan(rowsBefore);
  expect(
    await page.evaluate(() => localStorage.getItem("harness.composeBar")),
  ).toBe("0");
  await page.getByTestId("compose-toggle").tap();
  await expect(bar).toBeVisible();
});

test("one-finger swipe scrolls the terminal scrollback", async ({ page }) => {
  await openShell(page, "mob-scroll");
  const input = page.getByTestId("compose-input");
  await input.fill("seq 1 400");
  await page.getByTestId("compose-send").tap();
  const rows = page.locator(".xterm-rows");
  await expect(rows).toContainText("400");

  const cdp = await page.context().newCDPSession(page);
  const box = (await page.locator(".xterm-screen").boundingBox())!;
  const x = box.x + box.width / 2;
  // Finger down = content follows = older output comes into view.
  await swipe(page, cdp, x, box.y + 10, box.y + box.height - 10);
  await expect(rows).not.toContainText(/400\s*\$/);
  const mid = await rows.innerText();
  // Finger up scrolls back towards the newest output.
  for (let i = 0; i < 40 && !/400\s*\$/.test(await rows.innerText()); i++) {
    await swipe(page, cdp, x, box.y + box.height - 10, box.y + 10);
    await page.waitForTimeout(300);
  }
  await expect(rows).toContainText(/400\s*\$/);
  expect(await rows.innerText()).not.toBe(mid);
});

test.describe("portrait phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("the sidebar is a rail; expanding opens an overlay drawer without resizing the terminal", async ({
    page,
  }) => {
    await openShell(page, "mob-portrait");
    const side = page.locator("aside.sidebar");
    await expect(side).toHaveClass(/\brail\b/);
    expect((await side.boundingBox())!.width).toBeLessThanOrEqual(52);
    await expect(page.locator(".sidebar-resizer")).toBeHidden();

    const term = page.locator(".term-box");
    const before = (await term.boundingBox())!;
    expect(before.width).toBeGreaterThanOrEqual(390 - 48 - 6);
    const cols = await page
      .locator(".xterm-screen")
      .evaluate((el) => (el as HTMLElement).offsetWidth);

    await page.getByRole("button", { name: "Expand sidebar" }).tap();
    await expect(side).toHaveClass(/\bdrawer\b/);
    await expect(page.getByTestId("sidebar-backdrop")).toBeVisible();
    const drawer = (await side.boundingBox())!;
    expect(drawer.width).toBeGreaterThan(200);
    expect(drawer.width).toBeLessThanOrEqual(390 * 0.85 + 1);
    const during = (await term.boundingBox())!;
    expect(during.width).toBe(before.width);
    expect(during.x).toBe(before.x);
    expect(
      await page
        .locator(".xterm-screen")
        .evaluate((el) => (el as HTMLElement).offsetWidth),
    ).toBe(cols);
    // The saved desktop preference is untouched.
    expect(
      await page.evaluate(() => localStorage.getItem("harness.sidebarRail")),
    ).toBeNull();

    // Tapping the backdrop closes it; Escape closes it; choosing a session closes it.
    await page
      .getByTestId("sidebar-backdrop")
      .tap({ position: { x: 370, y: 400 } });
    await expect(side).toHaveClass(/\brail\b/);
    await page.getByRole("button", { name: "Expand sidebar" }).tap();
    await expect(side).toHaveClass(/\bdrawer\b/);
    await page.keyboard.press("Escape");
    await expect(side).toHaveClass(/\brail\b/);
    await page.getByRole("button", { name: "Expand sidebar" }).tap();
    await page
      .getByRole("button", { name: /mob-portrait/ })
      .first()
      .tap();
    await expect(side).toHaveClass(/\brail\b/);
    expect((await term.boundingBox())!.width).toBe(before.width);
  });
});
