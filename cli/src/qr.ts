// Renders text as a terminal QR code using UTF-8 blocks (no ANSI escapes).
//
// Each module is drawn as two characters wide and one row tall, which matches
// the roughly 1:2 width:height ratio of terminal cells and keeps the code
// square and scannable. qrcode's built-in utf8 renderer packs two modules per
// row, which is too dense to read from most screens.
import QRCode from "qrcode";

const QUIET_ZONE = 2; // modules of border, per the QR spec minimum

export async function renderQR(text: string): Promise<string> {
  const qr = QRCode.create(text, { errorCorrectionLevel: "M" });
  const size = qr.modules.size;
  const data = qr.modules.data;
  const span = size + QUIET_ZONE * 2;

  const lines: string[] = [];
  for (let y = 0; y < span; y += 1) {
    let line = "";
    for (let x = 0; x < span; x += 1) {
      const mx = x - QUIET_ZONE;
      const my = y - QUIET_ZONE;
      const inside = mx >= 0 && my >= 0 && mx < size && my < size;
      const dark = inside && data[my * size + mx] === 1;
      line += dark ? "██" : "  ";
    }
    lines.push(line);
  }
  return `${lines.join("\n")}\n`;
}
