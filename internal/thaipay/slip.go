package thaipay

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/velixio/paymux/internal/store"
)

const MaxSlipBytes = 3 << 20

var ErrSlip = errors.New("use a JPEG or PNG slip within 3 MiB")
var ErrOCR = errors.New("could not read the slip with Tesseract")

// ProcessSlip treats the decoded QR and OCR text as supporting evidence.
func ProcessSlip(ctx context.Context, imageData []byte) (amount int64, qr string, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(imageData))
	if err != nil || (format != "png" && format != "jpeg") ||
		cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 12000000 ||
		len(imageData) > MaxSlipBytes {
		return 0, "", ErrSlip
	}
	img, _, err := image.Decode(bytes.NewReader(imageData))
	if err != nil {
		return 0, "", ErrSlip
	}
	if bitmap, err := gozxing.NewBinaryBitmapFromImage(img); err == nil {
		if result, err := qrcode.NewQRCodeReader().DecodeWithoutHints(bitmap); err == nil {
			qr = strings.TrimSpace(result.GetText())
			if len(qr) > 512 {
				qr = ""
			}
		}
	}
	ocrCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ocrCtx, "tesseract", "stdin", "stdout", "-l", "tha+eng")
	cmd.Stdin = bytes.NewReader(imageData)
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return 0, qr, ErrOCR
	}
	output, readErr := io.ReadAll(io.LimitReader(pipe, 32<<10))
	_ = pipe.Close()
	if runErr := cmd.Wait(); runErr != nil || readErr != nil || len(output) == 32<<10 {
		return 0, qr, ErrOCR
	}
	amount, err = readAmount(string(output), false)
	return amount, qr, err
}

func (s *Service) UploadSlip(ctx context.Context, a store.Attempt, expected int64, imageData []byte) error {
	c, err := s.controller(ctx, a.ProviderAccountID)
	if err != nil {
		return err
	}
	order, err := c.State(ctx, a.ProviderRef)
	if err != nil {
		return err
	}
	amount, qr, err := ProcessSlip(ctx, imageData)
	if err != nil {
		return err
	}
	if order.Amount != expected || amount != expected {
		return ErrInvalid
	}
	return s.insert(ctx, a.ProviderAccountID, Evidence{
		ID: digest(imageData), Source: "slip", AttemptID: a.ID, Amount: amount, QR: qr, ObservedAt: time.Now(),
	})
}
