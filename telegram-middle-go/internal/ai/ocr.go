package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"unicode/utf8"

	"telegram-cs-go/internal/core"
)

// L1 OCR 引擎（对应 TS src/ai/ocr.ts）：只产出「首行字符数参考」和「低置信度候选流水号」给 AI 网关的护栏用。
// TS 版用可选依赖 tesseract.js；Go 版调用本机 tesseract CLI。未安装或识别失败时返回 nil，
// 护栏按「无 OCR 结果」降级（不阻断 VLM 输出）。

// OcrResult 对应 TS OcrResult。
type OcrResult struct {
	Lines []string `json:"lines"`
	// FirstLineLen 流水号所在首行的字符数（折行铁律护栏用）；无法判断为 nil。
	FirstLineLen *int `json:"firstLineLen"`
	// CandidateEids OCR 候选流水号（与 VLM 结果做交叉核对）。
	CandidateEids []string `json:"candidateEids"`
}

// OcrEngine 对应 TS OcrEngine。返回 (nil, nil) 表示「无 OCR 结果」。
type OcrEngine interface {
	Recognize(ctx context.Context, imageBase64, mime string) (*OcrResult, error)
}

var eidLineRe = regexp.MustCompile(`[ED][A-Za-z0-9]{12,}`)

// OcrResultFromLines 从 OCR 文本行计算护栏需要的两个量（纯函数）。
func OcrResultFromLines(rawLines []string) OcrResult {
	lines := []string{}
	for _, l := range rawLines {
		if t := strings.TrimSpace(l); t != "" {
			lines = append(lines, t)
		}
	}
	res := OcrResult{Lines: lines, CandidateEids: core.FindEidsInText(strings.Join(lines, "\n"))}
	for _, l := range lines {
		if eidLineRe.MatchString(l) {
			n := utf8.RuneCountInString(l) // 对应 TS [...line].length（按码点计数）
			res.FirstLineLen = &n
			break
		}
	}
	return res
}

// Tesseract 调用 tesseract CLI（`tesseract stdin stdout -l <lang>`，图片字节走 stdin）。
type Tesseract struct {
	Lang string
	// Bin 可执行文件名/路径，默认 "tesseract"。
	Bin string
	// Run 可注入的执行函数（测试用）；nil → exec.CommandContext。
	Run func(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, error)
}

// NewTesseract 创建 tesseract OCR 引擎；lang 为空时用 "eng"。
func NewTesseract(lang string) *Tesseract {
	if strings.TrimSpace(lang) == "" {
		lang = "eng"
	}
	return &Tesseract{Lang: lang, Bin: "tesseract"}
}

// Available 本机是否能找到 tesseract（注入了 Run 时视为可用）。
func (t *Tesseract) Available() bool {
	if t.Run != nil {
		return true
	}
	_, err := exec.LookPath(t.bin())
	return err == nil
}

func (t *Tesseract) bin() string {
	if t.Bin == "" {
		return "tesseract"
	}
	return t.Bin
}

// Recognize 识别图片；tesseract 不可用或识别失败时返回 (nil, nil)，与 TS 「返回 null」一致。
func (t *Tesseract) Recognize(ctx context.Context, imageBase64, _ string) (*OcrResult, error) {
	img, err := base64.StdEncoding.DecodeString(imageBase64)
	if err != nil {
		return nil, nil
	}
	run := t.Run
	if run == nil {
		if _, err := exec.LookPath(t.bin()); err != nil {
			return nil, nil
		}
		run = execRun
	}
	lang := t.Lang
	if lang == "" {
		lang = "eng"
	}
	out, err := run(ctx, t.bin(), []string{"stdin", "stdout", "-l", lang}, img)
	if err != nil {
		return nil, nil
	}
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	res := OcrResultFromLines(strings.Split(text, "\n"))
	return &res, nil
}

func execRun(ctx context.Context, bin string, args []string, stdin []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, errors.New(msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
