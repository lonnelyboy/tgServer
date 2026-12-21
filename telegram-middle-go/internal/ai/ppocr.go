package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// PpocrCPU 调用 tools/ppocr_cpu.py（RapidOCR + onnxruntime CPU），供 L1 使用。
// 未配置 / 脚本失败时返回 (nil, nil)，与 Tesseract 不可用时一致。
type PpocrCPU struct {
	// Python 解释器路径；空则用 PATH 里的 python。
	Python string
	// Script ppocr_cpu.py 路径；空则相对可执行文件/工作目录推断。
	Script string
	// Run 可注入（测试）；nil → exec.CommandContext。
	Run func(ctx context.Context, python string, args []string, stdin []byte) ([]byte, error)
}

type ppocrOutput struct {
	Lines []string `json:"lines"`
}

// NewPpocrCPU 创建 CPU PP-OCR 引擎。
func NewPpocrCPU(python, script string) *PpocrCPU {
	return &PpocrCPU{Python: python, Script: script}
}

func (p *PpocrCPU) pythonBin() string {
	if strings.TrimSpace(p.Python) != "" {
		return p.Python
	}
	return "python"
}

func (p *PpocrCPU) scriptPath() string {
	if strings.TrimSpace(p.Script) != "" {
		return p.Script
	}
	candidates := []string{
		filepath.Join("tools", "ppocr_cpu.py"),
		filepath.Join("..", "tools", "ppocr_cpu.py"),
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append([]string{
			filepath.Join(dir, "tools", "ppocr_cpu.py"),
			filepath.Join(dir, "..", "tools", "ppocr_cpu.py"),
		}, candidates...)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return filepath.Join("tools", "ppocr_cpu.py")
}

// Available 脚本与解释器是否可用。
func (p *PpocrCPU) Available() bool {
	if p.Run != nil {
		return true
	}
	if _, err := os.Stat(p.scriptPath()); err != nil {
		return false
	}
	_, err := exec.LookPath(p.pythonBin())
	if err != nil {
		// LookPath 对绝对路径也可能失败；直接 Stat。
		if st, e := os.Stat(p.pythonBin()); e == nil && !st.IsDir() {
			return true
		}
		return false
	}
	return true
}

// Recognize 识别图片；失败返回 (nil, nil)。
func (p *PpocrCPU) Recognize(ctx context.Context, imageBase64, _ string) (*OcrResult, error) {
	img, err := base64.StdEncoding.DecodeString(imageBase64)
	if err != nil || len(img) == 0 {
		return nil, nil
	}
	run := p.Run
	args := []string{"-E", "injected"}
	if run == nil {
		script := p.scriptPath()
		if _, err := os.Stat(script); err != nil {
			return nil, nil
		}
		run = execRun
		args = []string{"-E", script}
	}
	out, err := run(ctx, p.pythonBin(), args, img)
	if err != nil {
		return nil, nil
	}
	var parsed ppocrOutput
	if err := json.Unmarshal(bytes.TrimSpace(out), &parsed); err != nil {
		return nil, nil
	}
	res := OcrResultFromLines(parsed.Lines)
	return &res, nil
}
