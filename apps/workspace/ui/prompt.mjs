// Writes the instructions for the model, made from the components in src/library.tsx, to where the
// server embeds them.
import { writeFileSync } from "node:fs"
import { createServer } from "vite"

const vite = await createServer({ server: { middlewareMode: true, hmr: false, ws: false }, appType: "custom", logLevel: "error" })
const { library } = await vite.ssrLoadModule("/src/library.tsx")
const prompt = library.prompt({ preamble: "# OpenUI Lang", toolCalls: true, bindings: false })
writeFileSync(new URL("../dist/openui-prompt.txt", import.meta.url), prompt + "\n")
await vite.close()
