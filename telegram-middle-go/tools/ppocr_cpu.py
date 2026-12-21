#!/usr/bin/env python3
"""CPU PP-OCR helper for L1 (RapidOCR + onnxruntime CPUExecutionProvider).

Input: image bytes on stdin (or path as argv[1])
Output: JSON {"lines": ["...", ...]} on stdout
"""
from __future__ import annotations

import json
import os
import sys


def main() -> int:
    if len(sys.argv) > 1:
        path = sys.argv[1]
        with open(path, "rb") as f:
            data = f.read()
    else:
        data = sys.stdin.buffer.read()
    if not data:
        print(json.dumps({"lines": []}, ensure_ascii=False))
        return 0

    # Force CPU even if Azure EP is listed.
    os.environ.setdefault("ORT_TENSORRT_UNAVAILABLE", "1")

    from rapidocr_onnxruntime import RapidOCR

    engine = RapidOCR()
    result, _ = engine(data)
    lines: list[str] = []
    if result:
        for row in result:
            # row: [box, text, score]
            if len(row) >= 2 and row[1]:
                text = str(row[1]).strip()
                if text:
                    lines.append(text)
    print(json.dumps({"lines": lines}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except Exception as exc:  # noqa: BLE001 — surface as empty OCR to caller
        print(json.dumps({"lines": [], "error": str(exc)}, ensure_ascii=False), file=sys.stderr)
        raise SystemExit(1)
