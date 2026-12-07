import { expect, test, type APIRequestContext } from "./fixtures";
import { OWNER_EMAIL, OWNER_PASSWORD } from "./global-setup";

async function submitForm(request: APIRequestContext, from: string, to: string, form: Record<string, string>) {
  const page = await request.get(from);
  expect(page.ok()).toBe(true);
  const csrf = (await page.text()).match(/name="csrf" value="([^"]+)"/)?.[1];
  if (!csrf) throw new Error("The dashboard form is missing its CSRF field");
  return request.post(to, { form: { ...form, csrf }, maxRedirects: 0 });
}

test("PromptPay evidence stays pending until a simulated verification", async ({ page, browser, baseURL }) => {
  await page.goto("/dashboard/login");
  await page.getByLabel("Email address").fill(OWNER_EMAIL);
  await page.getByLabel("Password").fill(OWNER_PASSWORD);
  await page.getByRole("button", { name: /sign in|log in|continue/i }).click();
  await expect(page).toHaveURL(/\/dashboard\/(overview)?$/);

  const admin = page.request;
  expect((await submitForm(admin, "/dashboard/apps", "/dashboard/mode", {
    mode: "test", next: "/dashboard/apps",
  })).status()).toBe(303);
  const app = await submitForm(admin, "/dashboard/apps", "/dashboard/apps", {
    name: "PromptPay browser shop", slug: "promptpay-browser",
  });
  expect(app.status()).toBe(303);
  const appPath = app.headers().location;
  expect(appPath).toMatch(/^\/dashboard\/apps\/app_/);

  const keyReply = await submitForm(admin, appPath, appPath + "/keys", { mode: "test" });
  expect(keyReply.status()).toBe(200);
  const key = (await keyReply.text()).match(/pmx_test_sk_[A-Za-z0-9]+/)?.[0];
  if (!key) throw new Error("The PromptPay browser fixture did not receive a test API key");

  const deviceToken = "synthetic-promptpay-browser-device-token";
  const provider = await submitForm(admin, "/dashboard/providers/new?connector=promptpay", "/dashboard/providers", {
    connector: "promptpay", name: "PromptPay browser provider", mode: "test",
    app_id: appPath.split("/").at(-1)!, currency: "THB", purpose: "one_time",
    cfg_recipient_type: "mobile", cfg_recipient: "0812345678",
    cfg_device_token: deviceToken, cfg_sms_sender: "+66812345678",
  });
  expect(provider.status()).toBe(303);
  const account = provider.headers().location.split("/").at(-1);
  expect(account).toMatch(/^pa_/);

  const buyerContext = await browser.newContext({ baseURL });
  try {
    // The merchant API and buyer checkout use no dashboard cookies.
    const buyer = await buyerContext.newPage();
    const headers = { Authorization: "Bearer " + key };
    async function createPayment(ref: string) {
      const response = await buyerContext.request.post("/v1/payments", {
        headers: { ...headers, "Idempotency-Key": ref },
        data: { amount: 12345, currency: "THB", order_ref: ref,
          description: "PromptPay browser test", return_url: baseURL + "/checkout-result",
          customer: { name: "Test Buyer", email: "buyer@example.com", billing: { country: "TH" } } },
      });
      expect(response.status()).toBe(201);
      return await response.json() as { id: string; checkout_url: string };
    }
    async function status(id: string) {
      const response = await buyerContext.request.get("/v1/payments/" + id, { headers });
      expect(response.status()).toBe(200);
      return (await response.json()).status;
    }

    const first = await createPayment("promptpay-browser-first");
    expect((await createPayment("promptpay-browser-first")).id).toBe(first.id);
    // Resolve the exact checkout URL before the successful redirect leaves it.
    await buyer.goto(first.checkout_url);
    const qrURL = buyer.url();
    await expect(buyer.getByRole("img", { name: "PromptPay payment QR code" })).toBeVisible();
    await expect(buyer.getByRole("heading", { name: /฿123\.45/ })).toBeVisible();

    const report = { source: "sms", sender: "+66812345678", text: "เงินเข้า ๑๒๓.๔๕ บาท", observed_at: Date.now() };
    for (let i = 0; i < 2; i++) {
      const evidence = await buyerContext.request.post("/integrations/promptpay/device/" + account, {
        headers: { Authorization: "Bearer " + deviceToken }, data: report,
      });
      expect(evidence.status()).toBe(204);
    }
    expect(await status(first.id)).not.toBe("succeeded");
    await expect(buyer.getByRole("img", { name: "PromptPay payment QR code" })).toBeVisible();

    async function verify(id: string, amount: string, evidence?: string) {
      await page.goto("/dashboard/payments/" + id);
      await page.getByLabel("Bank transaction reference").fill("BANK-BROWSER-001");
      await page.getByLabel("Credited THB amount").fill(amount);
      if (evidence) await page.getByLabel("Evidence").selectOption(evidence);
      const result = page.waitForResponse((response) => response.url().endsWith("/promptpay/verify") && response.request().method() === "POST");
      await page.getByRole("button", { name: "Simulate verification" }).click();
      return (await result).status();
    }
    await page.goto("/dashboard/payments/" + first.id);
    const sms = page.getByRole("option", { name: /^sms ·/ });
    await expect(sms).toHaveCount(1);
    const evidence = (await sms.getAttribute("value"))!;
    expect(await verify(first.id, "100.00")).toBe(422);
    expect(await status(first.id)).not.toBe("succeeded");
    expect(await verify(first.id, "123.45", evidence)).toBe(200);
    await page.goto("/dashboard/payments/" + first.id);
    await expect(page.getByRole("button", { name: "Simulate verification" })).toHaveCount(0);
    expect(await status(first.id)).toBe("succeeded");

    await buyer.route("**/checkout-result?**", (route) => route.fulfill({ body: "Test merchant return" }));
    await buyer.goto(qrURL);
    await expect(buyer).toHaveURL(/\/checkout-result\?.*status=succeeded/);

    const second = await createPayment("promptpay-browser-second");
    await buyer.goto(second.checkout_url);
    await expect(buyer.getByRole("img", { name: "PromptPay payment QR code" })).toBeVisible();
    expect(await verify(second.id, "123.45")).toBe(409);
    expect(await status(second.id)).not.toBe("succeeded");
  } finally {
    await buyerContext.close();
  }
});
