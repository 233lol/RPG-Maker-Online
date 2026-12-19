import { createApp } from "vue";
import ElementPlus from "element-plus";
import zhCn from "element-plus/es/locale/lang/zh-cn";
import "element-plus/dist/index.css";
import "element-plus/theme-chalk/dark/css-vars.css";
import App from "./App.vue";
import router from "./router";
import { onUnauthorized } from "./api";
import { initTheme } from "./theme";
import { initLocale, t } from "./i18n";
import "./style.css";

initTheme();
initLocale();

onUnauthorized(() => {
  if (router.currentRoute.value.name !== "login") {
    void router.replace({ name: "login", query: { redirect: router.currentRoute.value.fullPath } });
  }
});

const app = createApp(App);
app.config.globalProperties.$t = t;
app.use(ElementPlus, { locale: zhCn });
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
