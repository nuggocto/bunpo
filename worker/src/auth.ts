import { createHash, timingSafeEqual } from "node:crypto";

const MIN_TOKEN_BYTES = 16;

export type AuthRole = "none" | "read" | "write";

export interface TokenDigests {
  writeDigest: Uint8Array;
  readDigest: Uint8Array;
}

export type TokenConfigResult =
  | { ok: true; digests: TokenDigests }
  | { ok: false; message: string };

const utf8Encoder = new TextEncoder();

function sha256Bytes(s: string): Uint8Array {
  return createHash("sha256").update(s).digest();
}

let cachedTokens: {
  writeToken: string | undefined;
  readToken: string | undefined;
  result: TokenConfigResult;
} | null = null;

// validateTokens checks both bearer tokens and returns their SHA-256 digests so
// timingSafeEqual always compares fixed 32-byte buffers without leaking lengths.
// Digests are cached per token pair so steady-state requests avoid hashing env
// secrets twice per request.
export function validateTokens(
  writeToken: string | undefined,
  readToken: string | undefined,
): TokenConfigResult {
  if (
    cachedTokens !== null &&
    cachedTokens.writeToken === writeToken &&
    cachedTokens.readToken === readToken
  ) {
    return cachedTokens.result;
  }

  let result: TokenConfigResult;
  if (!writeToken || utf8Encoder.encode(writeToken).byteLength < MIN_TOKEN_BYTES) {
    result = { ok: false, message: `BUNPO_QUEUE_TOKEN must be set and at least ${MIN_TOKEN_BYTES} bytes` };
  } else if (!readToken || utf8Encoder.encode(readToken).byteLength < MIN_TOKEN_BYTES) {
    result = { ok: false, message: `BUNPO_QUEUE_READ_TOKEN must be set and at least ${MIN_TOKEN_BYTES} bytes` };
  } else {
    const writeDigest = sha256Bytes(writeToken);
    const readDigest = sha256Bytes(readToken);
    if (timingSafeEqual(writeDigest, readDigest)) {
      result = { ok: false, message: "BUNPO_QUEUE_TOKEN and BUNPO_QUEUE_READ_TOKEN must not be equal" };
    } else {
      result = { ok: true, digests: { writeDigest, readDigest } };
    }
  }

  cachedTokens = { writeToken, readToken, result };
  return result;
}

// authenticateBearer always compares the presented token against both digests so
// response timing does not distinguish write-token matches from read-token matches.
export function authenticateBearer(authHeader: string | null, digests: TokenDigests): AuthRole {
  if (!authHeader || !authHeader.startsWith("Bearer ")) {
    return "none";
  }
  const token = authHeader.slice("Bearer ".length);
  if (token.length === 0) {
    return "none";
  }

  const presented = sha256Bytes(token);
  const isWrite = timingSafeEqual(presented, digests.writeDigest);
  const isRead = timingSafeEqual(presented, digests.readDigest);

  if (isWrite) {
    return "write";
  }
  if (isRead) {
    return "read";
  }
  return "none";
}
