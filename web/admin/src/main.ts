import { createApp } from "vue";
import "element-plus/theme-chalk/dark/css-vars.css";
import "element-plus/es/components/message/style/css";
import "element-plus/es/components/message-box/style/css";
import App from "./App.vue";
import router from "./router";
import { onUnauthorized } from "./api";
import { initTheme } from "./theme";
import { initLocale, t } from "./i18n";
import "./style.css";

initTheme();

onUnauthorized(() => {
  if (router.currentRoute.value.name !== "login") {
    void router.replace({ name: "login", query: { redirect: router.currentRoute.value.fullPath } });
  }
});

async function bootstrap() {
  await initLocale();
  const app = createApp(App);
  app.config.globalProperties.$t = t;
  app.use(router);
  app.mount("#app");

  // Installable tablet/desktop shell: register the service worker in production builds only.
  if (import.meta.env.PROD && "serviceWorker" in navigator) {
    window.addEventListener("load", () => {
      navigator.serviceWorker.register("/sw.js").catch(() => {
        /* offline shell is an enhancement; ignore registration failures (e.g. non-secure origins) */
      });
    });
  }
}

void bootstrap();
