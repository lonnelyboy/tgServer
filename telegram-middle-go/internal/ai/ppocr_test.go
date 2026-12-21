package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestPpocrCPURecognizeParsesLines(t *testing.T) {
	p := &PpocrCPU{
		Run: func(ctx context.Context, python string, args []string, stdin []byte) ([]byte, error) {
			out, _ := json.Marshal(ppocrOutput{Lines: []string{"E18236120202612150438s145daaa6f8", "商户单号 TX1"}})
			return out, nil
		},
	}
	img := base64.StdEncoding.EncodeToString([]byte("fake"))
	res, err := p.Recognize(context.Background(), img, "image/jpeg")
	if err != nil || res == nil {
		t.Fatalf("res=%v err=%v", res, err)
	}
	if len(res.CandidateEids) == 0 {
		t.Fatalf("want eid candidates, lines=%v", res.Lines)
	}
	if res.FirstLineLen == nil || *res.FirstLineLen <= 0 {
		t.Fatalf("firstLineLen=%v", res.FirstLineLen)
	}
}

func TestPpocrCPUUnavailableReturnsNil(t *testing.T) {
	p := NewPpocrCPU("python-not-exist-xyz", "no-such-script.py")
	res, err := p.Recognize(context.Background(), base64.StdEncoding.EncodeToString([]byte("x")), "")
	if res != nil || err != nil {
		t.Fatalf("want nil,nil got %v %v", res, err)
	}
}
