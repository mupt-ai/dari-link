#!/usr/bin/env bun
// Sets one release version on the package. In the monorepo it builds against
// the gateway beside it; released, against the gateway published at the same
// version. Usage: bun scripts/set-version.ts 1.2.3   (a leading "v" is accepted)
import { join, resolve } from "node:path";

const version = (process.argv[2] ?? "").replace(/^v/, "");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) {
  console.error(`usage: bun scripts/set-version.ts <semver>, got "${process.argv[2] ?? ""}"`);
  process.exit(1);
}
const root = resolve(import.meta.dir, "..");
async function edit(path: string, change: (manifest: any) => void) {
  const manifest = await Bun.file(join(root, path)).json();
  change(manifest);
  await Bun.write(join(root, path), `${JSON.stringify(manifest, null, 2)}\n`);
}
await edit("packages/link/package.json", (manifest) => {
  manifest.version = version;
  manifest.peerDependencies["@mupt-ai/dari-gateway"] = `^${version}`;
});
await edit("package.json", (manifest) => {
  manifest.devDependencies["@mupt-ai/dari-gateway"] = version;
  delete manifest.overrides;
});
console.log(`@mupt-ai/dari-link@${version}`);
