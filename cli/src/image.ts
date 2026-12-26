// Resolve image input for the AgentDM API: http(s) URLs and image data URLs
// pass through, local files are read and encoded as data URLs.
import { readFileSync, statSync } from "node:fs";
import { extname, basename } from "node:path";
import { UsageError } from "./errors.js";

export const MAX_IMAGE_BYTES = 10 * 1024 * 1024;

const ALLOWED_MIME = new Set([
  "image/jpeg",
  "image/png",
  "image/webp",
  "image/gif",
]);

const EXTENSION_MIME: Record<string, string> = {
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".png": "image/png",
  ".webp": "image/webp",
  ".gif": "image/gif",
};

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function detectMagicMime(data: Buffer): string | undefined {
  if (
    data.length >= 3 &&
    data[0] === 0xff &&
    data[1] === 0xd8 &&
    data[2] === 0xff
  ) {
    return "image/jpeg";
  }
  if (data.length >= 8 && data.subarray(0, 8).equals(PNG_SIGNATURE)) {
    return "image/png";
  }
  if (data.length >= 6) {
    const head = data.subarray(0, 6).toString("ascii");
    if (head === "GIF87a" || head === "GIF89a") {
      return "image/gif";
    }
  }
  if (
    data.length >= 12 &&
    data.subarray(0, 4).toString("ascii") === "RIFF" &&
    data.subarray(8, 12).toString("ascii") === "WEBP"
  ) {
    return "image/webp";
  }
  return undefined;
}

function validateDataUrl(input: string): string {
  const comma = input.indexOf(",");
  if (comma < 0) {
    throw new UsageError("invalid image data URL");
  }
  const meta = input.slice("data:".length, comma).toLowerCase();
  if (!meta.endsWith(";base64")) {
    throw new UsageError("image data URL must be base64-encoded");
  }
  const mime = meta.slice(0, -";base64".length);
  if (!ALLOWED_MIME.has(mime)) {
    throw new UsageError(
      `unsupported image MIME type "${mime || "(none)"}"; supported: image/jpeg, image/png, image/webp, image/gif`,
    );
  }
  const encoded = input.slice(comma + 1);
  if (!/^[A-Za-z0-9+/]*={0,2}$/.test(encoded) || encoded.length % 4 !== 0) {
    throw new UsageError("invalid base64 image data");
  }
  const decoded = Buffer.from(encoded, "base64");
  if (decoded.length === 0) {
    throw new UsageError("image data is empty");
  }
  if (decoded.length > MAX_IMAGE_BYTES) {
    throw new UsageError(
      `image is larger than the 10 MiB (${MAX_IMAGE_BYTES} byte) limit`,
    );
  }
  return input;
}

export function prepareImageInput(input: string): string {
  if (!input) {
    throw new UsageError("image input is empty");
  }

  if (/^https?:\/\//i.test(input)) {
    let parsed: URL;
    try {
      parsed = new URL(input);
    } catch {
      throw new UsageError(`invalid image URL: ${input}`);
    }
    if (
      (parsed.protocol !== "http:" && parsed.protocol !== "https:") ||
      !parsed.host
    ) {
      throw new UsageError("image URL must be an http(s) URL with a host");
    }
    return input;
  }

  if (/^data:/i.test(input)) {
    return validateDataUrl(input);
  }

  let stat;
  try {
    stat = statSync(input);
  } catch (error) {
    const code =
      error && typeof error === "object" && "code" in error
        ? String((error as NodeJS.ErrnoException).code)
        : "";
    if (code === "ENOENT") {
      throw new UsageError(`image file not found: ${input}`);
    }
    const detail = error instanceof Error ? error.message : String(error);
    throw new UsageError(`cannot read image file ${input}: ${detail}`);
  }
  if (!stat.isFile()) {
    throw new UsageError(`image path is not a file: ${input}`);
  }
  if (stat.size > MAX_IMAGE_BYTES) {
    throw new UsageError(
      `image is larger than the 10 MiB (${MAX_IMAGE_BYTES} byte) limit`,
    );
  }

  let data: Buffer;
  try {
    data = readFileSync(input);
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error);
    throw new UsageError(`cannot read image file ${input}: ${detail}`);
  }
  if (data.length === 0) {
    throw new UsageError(`image file is empty: ${input}`);
  }
  if (data.length > MAX_IMAGE_BYTES) {
    throw new UsageError(
      `image is larger than the 10 MiB (${MAX_IMAGE_BYTES} byte) limit`,
    );
  }

  const ext = extname(input).toLowerCase();
  const extMime = ext ? EXTENSION_MIME[ext] : undefined;
  if (ext && !extMime) {
    throw new UsageError(
      `unsupported image extension "${ext}"; supported: jpeg, png, webp, gif`,
    );
  }
  const magicMime = detectMagicMime(data);
  if (!magicMime) {
    throw new UsageError(
      `unsupported image format for ${basename(input)}; supported: jpeg, png, webp, gif`,
    );
  }
  if (extMime && extMime !== magicMime) {
    throw new UsageError(
      `image extension ${ext} does not match file contents (${magicMime})`,
    );
  }

  return `data:${magicMime};base64,${data.toString("base64")}`;
}
