package hub

// Repeatable PromptPay evidence scenarios on top of TestPromptPayEndToEnd:
// late/offline delivery windows, duplicate notification and slip ingestion,
// partial matching across same-amount orders, concurrent allocation races,
// device credential rotation, and the explicit proof that SMS/notification/slip
// evidence alone never changes a payment to succeeded.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	"sync"
	"testing"
	"time"

	"github.com/velixio/paymux/internal/store/storetest"
)

const ppSlipFixture = "../../scripts/smoke/testdata/promptpay-synthetic.png"

// ppEvent mirrors internal/thaipay.deviceEvent so the test can recompute the
// server-side evidence digest (sha256 of the canonical JSON).
type ppEvent struct {
	Source     string `json:"source"`
	Sender     string `json:"sender"`
	Text       string `json:"text"`
	ObservedAt int64  `json:"observed_at"`
}

func (e ppEvent) digest() string {
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type ppScenario struct {
	t           *testing.T
	srv         *running
	addr        string
	client      *http.Client
	key         string
	account     string
	deviceToken string
	smsSender   string
	notiPackage string
}

func startPPScenario(t *testing.T, database, directory string) *ppScenario {
	t.Helper()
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
	s := &ppScenario{
		t:           t,
		srv:         srv,
		addr:        addr,
		client:      &http.Client{Jar: jar, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		smsSender:   "+66812345678",
		notiPackage: "com.android.shell",
	}
	s.setup()
	return s
}

func (s *ppScenario) do(method, path, token, content string, body io.Reader) (int, string) {
	s.t.Helper()
	req, err := http.NewRequest(method, "http://"+s.addr+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, string(raw)
}

// doLocation is do plus the Location header (checkout and provider redirects).
func (s *ppScenario) doLocation(method, path, token, content string, body io.Reader) (int, string, string) {
	s.t.Helper()
	req, err := http.NewRequest(method, "http://"+s.addr+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return res.StatusCode, res.Header.Get("Location"), string(raw)
}

// tryPost is the goroutine-safe variant: no testing.T calls off the test goroutine.
func (s *ppScenario) tryPost(path, content string, body []byte) (int, error) {
	req, err := http.NewRequest("POST", "http://"+s.addr+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", content)
	res, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode, nil
}

func (s *ppScenario) csrf(path string) string {
	s.t.Helper()
	_, html := s.do("GET", path, "", "", nil)
	match := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(html)
	if match == nil {
		s.t.Fatalf("no CSRF token on %s", path)
	}
	return match[1]
}

func (s *ppScenario) form(path, from string, fields url.Values) (int, string) {
	s.t.Helper()
	fields.Set("csrf", s.csrf(from))
	return s.do("POST", path, "", "application/x-www-form-urlencoded", strings.NewReader(fields.Encode()))
}

func (s *ppScenario) setup() {
	s.t.Helper()
	code, body := s.form("/setup", "/setup", url.Values{
		"token": {setupTokenRE.FindString(s.srv.logs.String())}, "email": {"owner@example.com"},
		"password": {"correct horse battery staple"}, "password2": {"correct horse battery staple"},
		"org_name": {"PromptPay Scenarios"}, "app_name": {"PromptPay Scenario Store"},
	})
	if code != 200 {
		s.t.Fatalf("setup: %d %s", code, body)
	}
	key := regexp.MustCompile(`pmx_test_sk_[A-Za-z0-9]+`).FindString(body)
	if key == "" {
		s.t.Fatal("setup did not issue a test key")
	}
	s.key = key
	if code, _ := s.form("/dashboard/mode", "/dashboard/apps", url.Values{"mode": {"test"}, "next": {"/dashboard/apps"}}); code != 303 {
		s.t.Fatalf("mode switch: %d", code)
	}
	_, apps := s.do("GET", "/dashboard/apps", "", "", nil)
	appID := regexp.MustCompile(`app_[a-z0-9]+`).FindString(apps)
	if appID == "" {
		s.t.Fatal("test app missing")
	}
	s.deviceToken = "promptpay-scenario-device-token-0123456789"
	code, loc, _ := s.doLocation("POST", "/dashboard/providers", "", "application/x-www-form-urlencoded",
		strings.NewReader((&url.Values{
			"connector": {"promptpay"}, "name": {"PromptPay"}, "mode": {"test"}, "app_id": {appID},
			"currency": {"THB"}, "purpose": {"one_time"}, "cfg_recipient_type": {"mobile"}, "cfg_recipient": {"0812345678"},
			"cfg_device_token": {s.deviceToken}, "cfg_sms_sender": {s.smsSender}, "cfg_notification_package": {s.notiPackage},
			"csrf": {s.csrf("/dashboard/providers/new?connector=promptpay")},
		}).Encode()))
	if code != 303 {
		s.t.Fatalf("provider create: %d", code)
	}
	_, account, _ := strings.Cut(loc, "/dashboard/providers/")
	if !strings.HasPrefix(account, "pa_") {
		s.t.Fatalf("provider account missing: %q", loc)
	}
	s.account = account
}

// newPayment creates a THB test payment, opens its hosted checkout once (the
// baseline flow), and returns the payment id, attempt id and dashboard page.
func (s *ppScenario) newPayment(ref string) (id, attempt, page string) {
	s.t.Helper()
	payload, _ := json.Marshal(map[string]any{"amount": 12345, "currency": "THB", "order_ref": ref,
		"description": "PromptPay scenario", "return_url": "https://example.com/return",
		"customer": map[string]any{"name": "Test Buyer", "email": "buyer@example.com", "billing": map[string]string{"country": "TH"}}})
	code, raw := s.do("POST", "/v1/payments", s.key, "application/json", bytes.NewReader(payload))
	if code != 201 {
		s.t.Fatalf("create payment %s: %d %s", ref, code, raw)
	}
	var payment struct {
		ID          string
		CheckoutURL string `json:"checkout_url"`
	}
	if err := json.Unmarshal([]byte(raw), &payment); err != nil {
		s.t.Fatal(err)
	}
	co, err := url.Parse(payment.CheckoutURL)
	if err != nil {
		s.t.Fatal(err)
	}
	redirect, loc, _ := s.doLocation("GET", co.RequestURI(), "", "", nil)
	target, err := url.Parse(loc)
	if err != nil {
		s.t.Fatal(err)
	}
	if redirect != 303 || !strings.HasPrefix(target.Path, "/promptpay/") {
		s.t.Fatalf("checkout redirect = %d %q", redirect, loc)
	}
	page = "/dashboard/payments/" + payment.ID
	_, html := s.do("GET", page, "", "", nil)
	m := regexp.MustCompile(`name="attempt" value="(att_[a-z0-9]+)"`).FindStringSubmatch(html)
	if m == nil {
		s.t.Fatalf("PromptPay verification missing for %s", payment.ID)
	}
	return payment.ID, m[1], page
}

func (s *ppScenario) report(source, sender, text string, observedAt time.Time, token string) int {
	s.t.Helper()
	payload, _ := json.Marshal(map[string]any{"source": source, "sender": sender, "text": text,
		"observed_at": observedAt.UnixMilli()})
	code, _ := s.do("POST", "/integrations/promptpay/device/"+s.account, token, "application/json", bytes.NewReader(payload))
	return code
}

func (s *ppScenario) paymentSucceeded(id string) bool {
	s.t.Helper()
	_, raw := s.do("GET", "/v1/payments/"+id, s.key, "", nil)
	return strings.Contains(raw, `"status":"succeeded"`)
}

// evidenceRows counts rendered evidence lines of one source on the payment
// page (each row appears twice: once in the match list, once in the select).
func (s *ppScenario) evidenceRows(page, source string) int {
	s.t.Helper()
	_, html := s.do("GET", page, "", "", nil)
	return strings.Count(html, source+" ·") / 2
}

// firstEvidenceOption returns the first 64-hex evidence id offered on the page.
func (s *ppScenario) firstEvidenceOption(page string) string {
	s.t.Helper()
	_, html := s.do("GET", page, "", "", nil)
	m := regexp.MustCompile(`<option value="([0-9a-f]{64})">`).FindStringSubmatch(html)
	if m == nil {
		s.t.Fatalf("no evidence option on %s", page)
	}
	return m[1]
}

func (s *ppScenario) verify(page, attempt, amount, reference, evidence string) int {
	s.t.Helper()
	fields := url.Values{"attempt": {attempt}, "amount": {amount}, "reference": {reference}}
	if evidence != "" {
		fields.Set("evidence", evidence)
	}
	code, _ := s.form(page+"/promptpay/verify", page, fields)
	return code
}

func (s *ppScenario) uploadSlip(page, attempt string, image []byte) int {
	s.t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("csrf", s.csrf(page))
	_ = writer.WriteField("attempt", attempt)
	file, err := writer.CreateFormFile("slip", "slip.png")
	if err != nil {
		s.t.Fatal(err)
	}
	_, _ = file.Write(image)
	_ = writer.Close()
	code, _ := s.do("POST", page+"/promptpay/slip", "", writer.FormDataContentType(), &body)
	return code
}

func TestPromptPayScenarios(t *testing.T) {
	run := func(t *testing.T, database, directory string) {
		s := startPPScenario(t, database, directory)

		t.Run("late-and-stale-evidence-window", func(t *testing.T) {
			s.t = t
			id, attempt, page := s.newPayment("scenario-window")
			// Eight days old: outside the 7-day ingest window.
			if code := s.report("sms", s.smsSender, "Received 123.45 THB", time.Now().Add(-8*24*time.Hour), s.deviceToken); code != 422 {
				t.Fatalf("stale event: %d, want 422", code)
			}
			// Ten minutes in the future: outside the 5-minute skew guard.
			if code := s.report("sms", s.smsSender, "Received 123.45 THB", time.Now().Add(10*time.Minute), s.deviceToken); code != 422 {
				t.Fatalf("future event: %d, want 422", code)
			}
			// Six days old: accepted as a late (offline-queued) delivery, but it
			// predates this attempt, so it must not be offered as a match.
			late := ppEvent{Source: "sms", Sender: s.smsSender, Text: "Received 123.45 THB offline",
				ObservedAt: time.Now().Add(-6 * 24 * time.Hour).UnixMilli()}
			if code := s.report(late.Source, late.Sender, late.Text, time.UnixMilli(late.ObservedAt), s.deviceToken); code != 204 {
				t.Fatalf("late event: %d, want 204", code)
			}
			if rows := s.evidenceRows(page, "sms"); rows != 0 {
				t.Fatalf("pre-attempt evidence offered: %d rows, want 0", rows)
			}
			// Using its id anyway is refused: the amount matches but the observed
			// time falls outside the attempt window.
			if code := s.verify(page, attempt, "123.45", "LATEWINDOW01", late.digest()); code != 422 {
				t.Fatalf("verify with pre-attempt evidence: %d, want 422", code)
			}
			if s.paymentSucceeded(id) {
				t.Fatal("pre-attempt evidence settled the payment")
			}
			// The operator's own verification is what settles it, then replays.
			if code := s.verify(page, attempt, "123.45", "LATEWINDOW01", ""); code != 200 {
				t.Fatalf("verify without evidence: %d, want 200", code)
			}
			if code := s.verify(page, attempt, "123.45", "LATEWINDOW01", ""); code != 200 {
				t.Fatalf("idempotent replay: %d, want 200", code)
			}
			if !s.paymentSucceeded(id) {
				t.Fatal("payment not succeeded after verify")
			}
		})

		t.Run("duplicate-notification-and-slip-never-settle", func(t *testing.T) {
			s.t = t
			id, attempt, page := s.newPayment("scenario-dup")
			// Wrong credential is refused.
			if code := s.report("sms", s.smsSender, "Received 123.45 THB", time.Now(), "wrong-device-token-0123456789abcdef"); code != 401 {
				t.Fatalf("wrong token: %d, want 401", code)
			}
			// The same notification delivered three times (device retry / offline
			// redelivery) collapses to one evidence row.
			payload, _ := json.Marshal(map[string]any{"source": "notification", "sender": s.notiPackage,
				"text": "Received 123.45 THB", "observed_at": time.Now().UnixMilli()})
			for i := 0; i < 3; i++ {
				code, _ := s.do("POST", "/integrations/promptpay/device/"+s.account, s.deviceToken, "application/json", bytes.NewReader(payload))
				if code != 204 {
					t.Fatalf("notification delivery %d: %d, want 204", i, code)
				}
			}
			if rows := s.evidenceRows(page, "notification"); rows != 1 {
				t.Fatalf("notification rows after retries: %d, want 1", rows)
			}
			// Evidence of any source must not settle the payment by itself.
			if s.paymentSucceeded(id) {
				t.Fatal("notification evidence settled the payment")
			}
			// Duplicate slip upload (same bytes) stays idempotent and pending.
			if _, err := exec.LookPath("tesseract"); err != nil {
				t.Log("tesseract not on PATH; skipping slip ingestion half of the scenario")
				return
			}
			image, err := os.ReadFile(ppSlipFixture)
			if err != nil {
				t.Fatalf("read slip fixture: %v", err)
			}
			for i := 0; i < 2; i++ {
				if code := s.uploadSlip(page, attempt, image); code != 200 {
					t.Fatalf("slip upload %d: %d, want 200", i, code)
				}
			}
			if rows := s.evidenceRows(page, "slip"); rows != 1 {
				t.Fatalf("slip rows after duplicate upload: %d, want 1", rows)
			}
			if s.paymentSucceeded(id) {
				t.Fatal("slip evidence settled the payment")
			}
			// Only the explicit operator verification settles it.
			if code := s.verify(page, attempt, "123.45", "DUPSLIP00001", ""); code != 200 {
				t.Fatalf("verify: %d, want 200", code)
			}
			if !s.paymentSucceeded(id) {
				t.Fatal("payment not succeeded after verify")
			}
		})

		t.Run("partial-matching-same-amount-orders", func(t *testing.T) {
			s.t = t
			aID, aAttempt, aPage := s.newPayment("scenario-partial-a")
			bID, bAttempt, bPage := s.newPayment("scenario-partial-b")
			// One evidence row; both orders share the amount.
			if code := s.report("sms", s.smsSender, "Received 123.45 THB partial", time.Now(), s.deviceToken); code != 204 {
				t.Fatalf("evidence: %d, want 204", code)
			}
			ev := s.firstEvidenceOption(aPage)
			if code := s.verify(aPage, aAttempt, "123.45", "PARTIAL000001", ev); code != 200 {
				t.Fatalf("first order verify: %d, want 200", code)
			}
			if !s.paymentSucceeded(aID) {
				t.Fatal("first order not succeeded")
			}
			// The used evidence disappears from the second order's candidates.
			_, htmlB := s.do("GET", bPage, "", "", nil)
			if strings.Contains(htmlB, ev) {
				t.Fatal("evidence already allocated to order A still offered on order B")
			}
			// Allocating it again must be refused.
			if code := s.verify(bPage, bAttempt, "123.45", "PARTIAL000002", ev); code != 409 {
				t.Fatalf("second order with used evidence: %d, want 409", code)
			}
			if s.paymentSucceeded(bID) {
				t.Fatal("second order settled with evidence already allocated")
			}
			// The second order can still settle on its own merits.
			if code := s.verify(bPage, bAttempt, "123.45", "PARTIAL000002", ""); code != 200 {
				t.Fatalf("second order plain verify: %d, want 200", code)
			}
			if !s.paymentSucceeded(bID) {
				t.Fatal("second order not succeeded")
			}
		})

		t.Run("concurrent-allocation-single-winner", func(t *testing.T) {
			s.t = t
			// Race 1: one attempt verified by many goroutines — at least one
			// success, every other answer is a conflict code, money moves once.
			id, attempt, page := s.newPayment("scenario-race-same")
			if code := s.report("sms", s.smsSender, "Received 123.45 THB race", time.Now(), s.deviceToken); code != 204 {
				t.Fatalf("evidence: %d, want 204", code)
			}
			ev := s.firstEvidenceOption(page)
			csrf := s.csrf(page)
			const workers = 8
			codes := make([]int, workers)
			var wg sync.WaitGroup
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					form := url.Values{"csrf": {csrf}, "attempt": {attempt}, "amount": {"123.45"},
						"reference": {"RACESAME0001"}, "evidence": {ev}}
					code, err := s.tryPost(page+"/promptpay/verify", "application/x-www-form-urlencoded",
						[]byte(form.Encode()))
					if err != nil {
						codes[i] = -1
						return
					}
					codes[i] = code
				}(i)
			}
			wg.Wait()
			successes := 0
			for _, code := range codes {
				switch code {
				case 200:
					successes++
				case 409, 422:
					// Conflict, or an evidence-claimed race loser.
				default:
					t.Fatalf("unexpected verify code %d in %v", code, codes)
				}
			}
			if successes < 1 {
				t.Fatalf("no successful verify in race: %v", codes)
			}
			if !s.paymentSucceeded(id) {
				t.Fatal("payment not succeeded after same-attempt race")
			}

			// Race 2: two same-amount orders compete for one evidence row —
			// exactly one allocation wins, exactly one payment settles.
			aID, aAttempt, aPage := s.newPayment("scenario-race-a")
			bID, bAttempt, bPage := s.newPayment("scenario-race-b")
			if code := s.report("sms", s.smsSender, "Received 123.45 THB shared", time.Now(), s.deviceToken); code != 204 {
				t.Fatalf("shared evidence: %d, want 204", code)
			}
			shared := s.firstEvidenceOption(aPage)
			csrfA, csrfB := s.csrf(aPage), s.csrf(bPage)
			codesAB := make([]int, 2)
			var wg2 sync.WaitGroup
			wg2.Add(2)
			go func() {
				defer wg2.Done()
				form := url.Values{"csrf": {csrfA}, "attempt": {aAttempt}, "amount": {"123.45"},
					"reference": {"RACEALLOC001"}, "evidence": {shared}}
				code, err := s.tryPost(aPage+"/promptpay/verify", "application/x-www-form-urlencoded", []byte(form.Encode()))
				if err != nil {
					code = -1
				}
				codesAB[0] = code
			}()
			go func() {
				defer wg2.Done()
				form := url.Values{"csrf": {csrfB}, "attempt": {bAttempt}, "amount": {"123.45"},
					"reference": {"RACEALLOC002"}, "evidence": {shared}}
				code, err := s.tryPost(bPage+"/promptpay/verify", "application/x-www-form-urlencoded", []byte(form.Encode()))
				if err != nil {
					code = -1
				}
				codesAB[1] = code
			}()
			wg2.Wait()
			wins := 0
			for _, code := range codesAB {
				switch code {
				case 200:
					wins++
				case 409:
				default:
					t.Fatalf("unexpected cross-order race code %d in %v", code, codesAB)
				}
			}
			if wins != 1 {
				t.Fatalf("cross-order race winners = %d, want exactly 1 (%v)", wins, codesAB)
			}
			settled := 0
			if s.paymentSucceeded(aID) {
				settled++
			}
			if s.paymentSucceeded(bID) {
				settled++
			}
			if settled != 1 {
				t.Fatalf("settled payments = %d, want exactly 1", settled)
			}
		})

		t.Run("device-credential-rotation", func(t *testing.T) {
			s.t = t
			// Short tokens are refused at enrollment (connector validation).
			short, _ := s.form("/dashboard/providers", "/dashboard/providers/new?connector=promptpay", url.Values{
				"connector": {"promptpay"}, "name": {"Too Short"}, "mode": {"test"},
				"currency": {"THB"}, "purpose": {"one_time"}, "cfg_recipient_type": {"mobile"},
				"cfg_recipient": {"0812345678"}, "cfg_device_token": {"short-token"},
				"cfg_sms_sender": {s.smsSender},
			})
			if short != 400 {
				t.Fatalf("short device token create: %d, want 400", short)
			}
			// Rotate the token through the provider update form.
			rotated := "rotated-device-token-0123456789abcdef"
			providerPage := "/dashboard/providers/" + s.account
			code, body := s.form(providerPage, providerPage, url.Values{
				"name": {"PromptPay"}, "status": {"active"},
				"cfg_recipient_type": {"mobile"}, "cfg_device_token": {rotated},
				"cfg_sms_sender": {s.smsSender}, "cfg_notification_package": {s.notiPackage},
			})
			if code != 303 {
				t.Fatalf("rotate: %d %s", code, body)
			}
			// The old credential is dead; the new one works.
			observed := time.Now()
			if got := s.report("sms", s.smsSender, "Received 123.45 THB", observed, s.deviceToken); got != 401 {
				t.Fatalf("old token after rotation: %d, want 401", got)
			}
			if got := s.report("sms", s.smsSender, "Received 123.45 THB", observed, rotated); got != 204 {
				t.Fatalf("rotated token: %d, want 204", got)
			}
			// A wrong sender is refused even with a valid token.
			if got := s.report("sms", "+66000000000", "Received 123.45 THB", observed, rotated); got != 401 {
				t.Fatalf("wrong sender: %d, want 401", got)
			}
			s.deviceToken = rotated
		})
	}
	t.Run("sqlite", func(t *testing.T) { dir := t.TempDir(); run(t, "sqlite://"+dir+"/paymux.db", dir) })
	t.Run("postgres", func(t *testing.T) { run(t, storetest.PostgresURL(t), t.TempDir()) })
}
