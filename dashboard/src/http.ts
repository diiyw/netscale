const JSON_CONTENT_TYPE = "application/json; charset=utf-8";
const MAX_JSON_BODY_BYTES = 64 * 1024;

export class HttpError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

export function json(data: unknown, status = 200, headers?: HeadersInit): Response {
  const responseHeaders = new Headers(headers);
  responseHeaders.set("Content-Type", JSON_CONTENT_TYPE);
  responseHeaders.set("Cache-Control", "no-store");
  return new Response(JSON.stringify(data), { status, headers: responseHeaders });
}

export function errorResponse(error: unknown): Response {
  if (error instanceof HttpError) {
    return json({ error: error.message }, error.status);
  }
  console.error("unhandled worker error", error);
  return json({ error: "internal server error" }, 500);
}

export async function readJson<T>(request: Request): Promise<T> {
  const declaredLength = Number(request.headers.get("Content-Length") ?? "0");
  if (Number.isFinite(declaredLength) && declaredLength > MAX_JSON_BODY_BYTES) {
    throw new HttpError(413, "request body is too large");
  }

  const body = await request.text();
  if (new TextEncoder().encode(body).byteLength > MAX_JSON_BODY_BYTES) {
    throw new HttpError(413, "request body is too large");
  }
  try {
    return JSON.parse(body) as T;
  } catch {
    throw new HttpError(400, "request body must be valid JSON");
  }
}

export function bearerToken(request: Request): string {
  const value = request.headers.get("Authorization")?.trim() ?? "";
  if (!value.toLowerCase().startsWith("bearer ")) {
    return "";
  }
  return value.slice(7).trim();
}

export function internalRequest(request: Request, pathname: string, preserveSearch = false): Request {
  const url = new URL(request.url);
  url.pathname = pathname;
  if (!preserveSearch) {
    url.search = "";
  }
  return new Request(url, request);
}
