import { env, SELF } from "cloudflare:test";
import { beforeEach, describe, expect, it } from "vitest";

const base = "https://releases.test";
const archive = "togo_1.2.3_linux_amd64.tar.gz";

async function publish(version: string, files: Record<string, string>) {
  for (const [name, body] of Object.entries(files)) {
    await env.RELEASES.put(`download/${version}/${name}`, body);
  }
  await env.RELEASES.put("latest", `${version}\n`);
}

beforeEach(async () => {
  const listed = await env.RELEASES.list();
  for (const object of listed.objects) await env.RELEASES.delete(object.key);
});

describe("latest", () => {
  it("redirects to the tag page of the newest version", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums" });
    const res = await SELF.fetch(`${base}/latest`, { redirect: "manual" });
    expect(res.status).toBe(302);
    expect(res.headers.get("location")).toBe(`${base}/tag/v1.2.3`);
  });

  it("ends on a page that answers 200 when followed", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums" });
    const res = await SELF.fetch(`${base}/latest`);
    expect(res.status).toBe(200);
    expect(new URL(res.url).pathname).toBe("/tag/v1.2.3");
  });

  it("is 404 with nothing published", async () => {
    const res = await SELF.fetch(`${base}/latest`, { redirect: "manual" });
    expect(res.status).toBe(404);
  });

  it("is 404 when the stored value is not a version", async () => {
    await env.RELEASES.put("latest", "https://example.com/x");
    const res = await SELF.fetch(`${base}/latest`, { redirect: "manual" });
    expect(res.status).toBe(404);
  });
});

describe("tag", () => {
  it("is 404 for a version that was not published", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums" });
    expect((await SELF.fetch(`${base}/tag/v1.2.4`)).status).toBe(404);
    expect((await SELF.fetch(`${base}/tag/latest`)).status).toBe(404);
  });
});

describe("download", () => {
  it("serves an asset with its length", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums", [archive]: "archive bytes" });
    const res = await SELF.fetch(`${base}/download/v1.2.3/${archive}`);
    expect(res.status).toBe(200);
    expect(res.headers.get("content-length")).toBe("13");
    expect(res.headers.get("cache-control")).toContain("immutable");
    expect(await res.text()).toBe("archive bytes");
  });

  it("answers HEAD without a body", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums" });
    const res = await SELF.fetch(`${base}/download/v1.2.3/SHA256SUMS`, { method: "HEAD" });
    expect(res.status).toBe(200);
    expect(res.headers.get("content-length")).toBe("4");
    expect(res.headers.get("cache-control")).toBe("public, max-age=300");
    expect(await res.text()).toBe("");
  });

  it("is 404 for a missing asset, an unknown name and a bad version", async () => {
    await publish("v1.2.3", { SHA256SUMS: "sums", "notes.txt": "x" });
    for (const path of [
      `/download/v1.2.3/${archive}`,
      "/download/v1.2.3/notes.txt",
      "/download/1.2.3/SHA256SUMS",
      "/download/v1.2.3/..%2F..%2Flatest",
      "/download/v1.2.3/SHA256SUMS/extra",
      "/latest/download/install.sh",
      "/",
    ]) {
      expect((await SELF.fetch(`${base}${path}`, { redirect: "manual" })).status, path).toBe(404);
    }
  });

  it("refuses other methods", async () => {
    const res = await SELF.fetch(`${base}/latest`, { method: "POST" });
    expect(res.status).toBe(405);
    expect(res.headers.get("allow")).toBe("GET, HEAD");
  });
});
