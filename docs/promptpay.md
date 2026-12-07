# Thai payments with PromptPay

The PromptPay demo uses test-mode THB one-time payments. Paymux displays a merchant-presented QR for the exact amount, using the [Bank of Thailand Thai QR Payment Standard](https://www.bot.or.th/content/dam/bot/documents/th/our-roles/payment-systems/about-payment-systems/ThaiQRCode_Payment_Standard.pdf#page=15). Use a synthetic recipient and decode the QR without sending funds. A dashboard operator can exercise settlement with a synthetic transaction reference.

## Provider account and routing

1. Add **Thai Payment · PromptPay** under **Providers** in the dashboard. Choose a recipient type and enter a synthetic PromptPay identifier.
2. Link the provider account to the intended app. Enable THB and the one-time purpose. Check the app’s routing rule selects PromptPay for THB.
3. For a device integration, configure a random device token and the exact bank SMS sender, Android package, or both. Use a dedicated test token and provider account. The device endpoint is `https://<paymux-host>/integrations/promptpay/device/<provider-account-id>`.

The checkout displays the demo QR for 15 minutes.

## Android evidence

Build the companion with JDK 21, Android API 35, and Android SDK Build Tools 35.0.0. Set `JAVA_HOME` and `ANDROID_HOME`, then run `bash android/bridge/build.sh`. The build produces a development-signed APK at `android/bridge/build/paymux-thai-bridge.apk`.

Install it on the bank-alert device and enter the exact endpoint, token, and sender or package configured on the provider account. Grant SMS permission for SMS and enable notification access for bank app notifications. The bridge forwards incoming-credit messages from the configured sources and retries queued events when connectivity returns. Use HTTPS outside the emulator or local development.

The server recognizes incoming-credit messages in Thai or English that show one unambiguous THB amount. Use synthetic messages for the demo. Bank-specific formats are unverified.

## Slip evidence and verification

Run Paymux with Tesseract on its executable search path and the `tha` and `eng` models installed. The upstream distroless image does not bundle Tesseract. QR decoding runs in Paymux.

On the payment detail page, use **Read slip** to upload a JPEG or PNG up to 3 MiB and review the decoded QR and extracted amount. The same section shows SMS and notifications matching the account, amount, and time of the attempt. An identical amount can appear on multiple test orders.

Enter the synthetic credited amount and a unique synthetic reference. Select matching evidence if available, then choose **Simulate verification**. Paymux audits the action, prevents reuse of the reference or selected evidence, and applies the result through the existing payment lifecycle.

## Local integration checks

Run `go test -race ./connectors/promptpay ./pkg/hub -run 'Test(ThaiQRKnownPayload|PromptPayEndToEnd)'`. To run the same flow on PostgreSQL, set `PAYMUX_TEST_POSTGRES_URL` to an isolated PostgreSQL instance and set `PAYMUX_REQUIRE_PG=1`.

Set `PAYMUX_THAI_TEST_SLIP` to the absolute path of the synthetic PNG fixture at `scripts/smoke/testdata/promptpay-synthetic.png` when running the real OCR integration. Android testing uses a dedicated test emulator with the development APK installed and SMS permission granted. Set `PAYMUX_THAI_TEST_ANDROID` to its adb serial to exercise Android SMS and notification delivery against the test hub. The test configures the development app on that emulator.
