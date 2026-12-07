package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/velixio/paymux/internal/store/storetest"
)

func TestPromptPayEndToEnd(t *testing.T) {
	run := func(t *testing.T, database, directory string) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := listener.Addr().String()
		listener.Close()
		cfg := testConfig(t, database, directory)
		cfg.Listen = addr
		cfg.DevSkip2FA = true
		cfg.BaseURL, _ = url.Parse("http://" + addr)
		srv := startApp(t, cfg)
		waitReady(t, srv)
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		do := func(method, path, token, content string, body io.Reader, want int) (http.Header, string) {
			t.Helper()
			req, err := http.NewRequest(method, "http://"+addr+path, body)
			if err != nil {
				t.Fatal(err)
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if content != "" {
				req.Header.Set("Content-Type", content)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			raw, err := io.ReadAll(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if res.StatusCode != want {
				t.Fatalf("%s %s = %d, want %d\n%.1200s", method, path, res.StatusCode, want, raw)
			}
			return res.Header, string(raw)
		}
		csrf := func(path string) string {
			t.Helper()
			_, html := do("GET", path, "", "", nil, 200)
			match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(html)
			if match == nil {
				t.Fatalf("no CSRF token on %s", path)
			}
			return match[1]
		}
		form := func(path, from string, fields url.Values, want int) (http.Header, string) {
			t.Helper()
			fields.Set("csrf", csrf(from))
			return do("POST", path, "", "application/x-www-form-urlencoded", strings.NewReader(fields.Encode()), want)
		}
		_, setup := form("/setup", "/setup", url.Values{
			"token": {setupTokenRE.FindString(srv.logs.String())}, "email": {"owner@example.com"},
			"password": {"correct horse battery staple"}, "password2": {"correct horse battery staple"},
			"org_name": {"PromptPay Test"}, "app_name": {"PromptPay Store"},
		}, 200)
		key := regexp.MustCompile(`pmx_test_sk_[A-Za-z0-9]+`).FindString(setup)
		if key == "" {
			t.Fatal("setup did not issue a test key")
		}
		form("/dashboard/mode", "/dashboard/apps", url.Values{"mode": {"test"}, "next": {"/dashboard/apps"}}, 303)
		_, apps := do("GET", "/dashboard/apps", "", "", nil, 200)
		appID := regexp.MustCompile(`app_[a-z0-9]+`).FindString(apps)
		if appID == "" {
			t.Fatal("test app missing")
		}
		const deviceToken = "promptpay-test-device-secret-0123456789"
		provider, _ := form("/dashboard/providers", "/dashboard/providers/new?connector=promptpay", url.Values{
			"connector": {"promptpay"}, "name": {"PromptPay"}, "mode": {"test"}, "app_id": {appID},
			"currency": {"THB"}, "purpose": {"one_time"}, "cfg_recipient_type": {"mobile"}, "cfg_recipient": {"0812345678"},
			"cfg_device_token": {deviceToken}, "cfg_sms_sender": {"+66812345678"}, "cfg_notification_package": {"com.android.shell"},
		}, 303)
		_, account, _ := strings.Cut(provider.Get("Location"), "/dashboard/providers/")
		if !strings.HasPrefix(account, "pa_") {
			t.Fatal("provider account missing")
		}
		newPayment := func(ref string) (id, attempt, path string) {
			t.Helper()
			payload, _ := json.Marshal(map[string]any{"amount": 12345, "currency": "THB", "order_ref": ref, "description": "PromptPay test", "return_url": "https://example.com/return", "customer": map[string]any{"name": "Test Buyer", "email": "buyer@example.com", "billing": map[string]string{"country": "TH"}}})
			_, raw := do("POST", "/v1/payments", key, "application/json", bytes.NewReader(payload), 201)
			var payment struct {
				ID          string
				CheckoutURL string `json:"checkout_url"`
			}
			if err := json.Unmarshal([]byte(raw), &payment); err != nil {
				t.Fatal(err)
			}
			co, err := url.Parse(payment.CheckoutURL)
			if err != nil {
				t.Fatal(err)
			}
			hdr, _ := do("GET", co.RequestURI(), "", "", nil, 303)
			hp, err := url.Parse(hdr.Get("Location"))
			if err != nil || !strings.HasPrefix(hp.Path, "/promptpay/") {
				t.Fatalf("checkout redirect = %q", hdr.Get("Location"))
			}
			path = hp.RequestURI()
			_, html := do("GET", path, "", "", nil, 200)
			if !strings.Contains(html, "PromptPay payment QR code") || !strings.Contains(html, "123.45") {
				t.Fatal("hosted PromptPay checkout missing QR or amount")
			}
			_, review := do("GET", "/dashboard/payments/"+payment.ID, "", "", nil, 200)
			m := regexp.MustCompile(`name="attempt" value="(att_[a-z0-9]+)"`).FindStringSubmatch(review)
			if m == nil {
				t.Fatal("PromptPay verification missing from dashboard")
			}
			return payment.ID, m[1], path
		}
		id, attempt, checkout := newPayment("first")
		devicePath := "/integrations/promptpay/device/" + account
		report, _ := json.Marshal(map[string]any{
			"source": "sms", "sender": "+66812345678", "text": "เงินเข้า ๑๒๓.๔๕ บาท", "observed_at": time.Now().UnixMilli(),
		})
		do("POST", devicePath, "incorrect", "application/json", bytes.NewReader(report), 401)
		for range 2 {
			do("POST", devicePath, deviceToken, "application/json", bytes.NewReader(report), 204)
		}
		path := "/dashboard/payments/" + id
		_, page := do("GET", path, "", "", nil, 200)
		if strings.Count(page, "<option value=") == 0 || !strings.Contains(page, "sms ·") {
			t.Fatal("SMS evidence did not match")
		}
		if serial := os.Getenv("PAYMUX_THAI_TEST_ANDROID"); serial != "" && strings.HasSuffix(t.Name(), "/sqlite") {
			promptPayAndroid(t, serial, addr, devicePath, deviceToken, func() bool {
				_, current := do("GET", path, "", "", nil, 200)
				return strings.Count(current, "sms ·") >= 4 && strings.Contains(current, "notification ·")
			})
		}
		if fixture := os.Getenv("PAYMUX_THAI_TEST_SLIP"); fixture != "" {
			img, err := os.ReadFile(fixture)
			if err != nil {
				t.Fatal(err)
			}
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			_ = writer.WriteField("csrf", csrf(path))
			_ = writer.WriteField("attempt", attempt)
			file, err := writer.CreateFormFile("slip", "slip.png")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = file.Write(img)
			_ = writer.Close()
			_, page := do("POST", path+"/promptpay/slip", "", writer.FormDataContentType(), body, 200)
			if !strings.Contains(page, "QR <code>") {
				t.Fatal("uploaded slip QR data missing")
			}
		}
		_, before := do("GET", "/v1/payments/"+id, key, "", nil, 200)
		if strings.Contains(before, `"status":"succeeded"`) {
			t.Fatal("evidence unexpectedly captured the payment")
		}
		form(path+"/promptpay/verify", path, url.Values{"attempt": {attempt}, "amount": {"100.00"}, "reference": {"BANK000001"}}, 422)
		for range 2 {
			form(path+"/promptpay/verify", path, url.Values{"attempt": {attempt}, "amount": {"123.45"}, "reference": {"BANK000001"}}, 200)
		}
		_, paid := do("GET", "/v1/payments/"+id, key, "", nil, 200)
		if !strings.Contains(paid, `"status":"succeeded"`) {
			t.Fatalf("payment status: %s", paid)
		}
		do("GET", checkout, "", "", nil, 303)
		id2, attempt2, _ := newPayment("second")
		path2 := "/dashboard/payments/" + id2
		form(path2+"/promptpay/verify", path2, url.Values{"attempt": {attempt2}, "amount": {"123.45"}, "reference": {"BANK000001"}}, 409)
		shutdown(t, srv)
	}
	t.Run("sqlite", func(t *testing.T) { dir := t.TempDir(); run(t, "sqlite://"+dir+"/paymux.db", dir) })
	t.Run("postgres", func(t *testing.T) { run(t, storetest.PostgresURL(t), t.TempDir()) })
}

func promptPayAndroid(t *testing.T, serial, addr, path, token string, delivered func() bool) {
	t.Helper()
	adb := func(input string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "adb", append([]string{"-s", serial}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("adb %s: %v: %s", args[0], err, out)
		}
		return string(out)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	adb("", "reverse", "tcp:"+port, "tcp:"+port)
	t.Cleanup(func() { _ = exec.Command("adb", "-s", serial, "reverse", "--remove", "tcp:"+port).Run() })
	adb("", "shell", "am", "force-stop", "io.paymux.thai")
	config := `<map><string name="endpoint">http://127.0.0.1:` + port + path + `</string><string name="token">` + token + `</string><string name="sms">+66812345678</string><string name="notification">com.android.shell</string></map>`
	adb(config, "shell", "run-as io.paymux.thai sh -c 'mkdir -p shared_prefs && cat > shared_prefs/bridge.xml'")
	adb("", "shell", "am", "start", "-n", "io.paymux.thai/.SettingsActivity")
	adb("", "shell", "cmd", "notification", "allow_listener", "io.paymux.thai/.BankNotifications")
	// The listener service rebinds asynchronously after force-stop; a
	// notification posted before the bind completes is dropped for good.
	bound := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if strings.Contains(adb("", "shell", "dumpsys notification"),
			"BankNotifications} (user 0): android.service.notification.INotificationListener") {
			bound = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !bound {
		t.Fatal("the notification listener did not rebind after restart")
	}
	adb("", "emu", "sms", "send", "+66812345678", "Amount received 123.45 THB")
	// One shell argument: adb joins multi-arg shell commands with spaces and
	// the device shell re-splits them, truncating the notification text to the
	// first word, which the bridge's incoming-credit filter then rejects.
	// A rooted adbd (adb root) also makes this command fail outright with
	// NameNotFoundException: root — run adb unroot before this test.
	adb("", "shell", "cmd notification post -t 'Test bank' paymux-thai 'Amount received 123.45 THB'")
	for deadline := time.Now().Add(35 * time.Second); time.Now().Before(deadline); {
		if delivered() {
			return
		}
		_ = exec.Command("adb", "-s", serial, "shell", "cmd", "jobscheduler", "run", "-f", "io.paymux.thai", "35519").Run()
		time.Sleep(time.Second)
	}
	t.Fatal("the Android companion did not deliver both SMS and notification evidence")
}
