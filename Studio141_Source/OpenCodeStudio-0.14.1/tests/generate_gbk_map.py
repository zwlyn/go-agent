"""Generate the embedded GBK double-byte mapping; no Python required at runtime."""
import struct
from pathlib import Path
with (Path(__file__).resolve().parent.parent / 'internal' / 'spreadsheet' / 'gbk-map.bin').open('wb') as f:
    for a in range(0x81, 0xff):
        for b in list(range(0x40, 0x7f)) + list(range(0x80, 0xff)):
            try:
                v = ord(bytes([a, b]).decode('gbk'))
            except (UnicodeError, TypeError):
                v = 0
            f.write(struct.pack('<H', v))
