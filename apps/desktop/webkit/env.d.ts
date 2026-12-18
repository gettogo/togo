// The little of Node the WebKit tests and their configuration read.
declare const process: { readonly env: Readonly<Record<string, string | undefined>> };

declare module "node:fs" {
  export function readdirSync(path: string): string[];
  export function readFileSync(path: string, encoding: "utf8"): string;
  export function existsSync(path: string): boolean;
}
