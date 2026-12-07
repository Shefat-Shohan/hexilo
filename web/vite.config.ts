import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// In dev, /api is proxied to the Go engine on :8090 (local run).
export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    port: 5174, // 5173 is often taken by another local Vite app
    proxy: { "/api": "http://localhost:8090", "/healthz": "http://localhost:8090" },
  },
});
