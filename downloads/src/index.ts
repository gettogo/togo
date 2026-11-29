// Serves helper releases from an R2 bucket with the same paths as GitHub
// releases, so the installer and `togo update` can fetch from either host.
// Read-only: nothing here writes to the bucket.

export interface Env {
  RELEASES: R2Bucket;
}

const VERSION = /^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$/;
const ASSET =
  /^(SHA256SUMS|SHA256SUMS\.minisig|BUILDINFO\.json|install\.sh|togo_[0-9A-Za-z.-]+_(darwin|linux)_(amd64|arm64)\.tar\.gz)$/;
const SUMS = "SHA256SUMS";

function validVersion(v: string): boolean {
  return v.length <= 64 && VERSION.test(v);
}

function text(status: number, body: string, headers: Record<string, string> = {}): Response {
  return new Response(body, {
    status,
    headers: { "content-type": "text/plain; charset=utf-8", "x-content-type-options": "nosniff", ...headers },
  });
}

const notFound = () => text(404, "not found\n", { "cache-control": "no-store" });

async function latest(env: Env, url: URL): Promise<Response> {
  const object = await env.RELEASES.get("latest");
  if (!object) return notFound();
  const version = (await object.text()).trim();
  if (!validVersion(version)) return notFound();
  return new Response(null, {
    status: 302,
    headers: { location: new URL(`/tag/${version}`, url).toString(), "cache-control": "public, max-age=60" },
  });
}

async function tag(env: Env, version: string): Promise<Response> {
  if (!validVersion(version)) return notFound();
  const head = await env.RELEASES.head(`download/${version}/${SUMS}`);
  if (!head) return notFound();
  return text(200, `togo ${version}\n`, { "cache-control": "public, max-age=60" });
}

async function download(env: Env, version: string, name: string, method: string): Promise<Response> {
  if (!validVersion(version) || !ASSET.test(name)) return notFound();
  const key = `download/${version}/${name}`;
  const object = method === "HEAD" ? await env.RELEASES.head(key) : await env.RELEASES.get(key);
  if (!object) return notFound();
  const headers = new Headers({
    "content-type": "application/octet-stream",
    "content-length": String(object.size),
    "content-disposition": `attachment; filename="${name}"`,
    etag: object.httpEtag,
    // A published archive never changes: a release is signed once. The small
    // files are kept for minutes, so a corrected upload is seen soon.
    "cache-control": name.endsWith(".tar.gz") ? "public, max-age=31536000, immutable" : "public, max-age=300",
    "x-content-type-options": "nosniff",
  });
  const body = "body" in object ? (object as R2ObjectBody).body : null;
  return new Response(body, { status: 200, headers });
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    if (request.method !== "GET" && request.method !== "HEAD") {
      return text(405, "method not allowed\n", { allow: "GET, HEAD" });
    }
    const url = new URL(request.url);
    const parts = url.pathname.split("/").filter((p) => p !== "");
    if (parts.length === 1 && parts[0] === "latest") return latest(env, url);
    if (parts.length === 2 && parts[0] === "tag") return tag(env, parts[1]);
    if (parts.length === 3 && parts[0] === "download") {
      return download(env, parts[1], parts[2], request.method);
    }
    return notFound();
  },
} satisfies ExportedHandler<Env>;
