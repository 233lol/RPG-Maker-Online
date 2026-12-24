import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import Components from "unplugin-vue-components/vite";
import { ElementPlusResolver } from "unplugin-vue-components/resolvers";
import { fileURLToPath } from "node:url";
import { injectServiceWorkerVersion } from "./scripts/sw-version.mjs";

export default defineConfig({
  plugins: [
    vue(),
    Components({
      dts: false,
      resolvers: [ElementPlusResolver({ importStyle: "css", directives: true })],
    }),
    {
      name: "rmo-sw-version",
      apply: "build",
      closeBundle() {
        const dist = fileURLToPath(new URL("./dist", import.meta.url));
        const version = injectServiceWorkerVersion(dist);
        console.log(`service worker cache version: ${version}`);
      },
    },
  ],
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:8080",
      "/launch": "http://127.0.0.1:8080",
    },
  },
  build: {
    outDir: "dist",
    emptyOutDir: false,
    chunkSizeWarningLimit: 800,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          if (id.includes("/vue/") || id.includes("/@vue/") || id.includes("/vue-router/")) return "vue-vendor";
          return undefined;
        },
      },
    },
  },
});
