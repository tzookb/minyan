import path from "node:path"
import tailwindcss from "@tailwindcss/vite"
import react from "@vitejs/plugin-react"
import { defineConfig } from "vite"

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  // The Go server embeds ../dist, so a build has to be committed with the source.
  build: { outDir: "../dist", emptyOutDir: true },
  // npm run dev: the page from Vite, the API from a running Go server.
  server: { proxy: { "/api": "http://127.0.0.1:8080" } },
})
