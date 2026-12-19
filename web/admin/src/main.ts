import { createApp } from "vue";
import ElementPlus from "element-plus";
import zhCn from "element-plus/es/locale/lang/zh-cn";
import "element-plus/dist/index.css";
import "element-plus/theme-chalk/dark/css-vars.css";
import App from "./App.vue";
import router from "./router";
import { onUnauthorized } from "./api";
import "./style.css";

onUnauthorized(() => {
  if (router.currentRoute.value.name !== "login") {
    void router.replace({ name: "login", query: { redirect: router.currentRoute.value.fullPath } });
  }
});

const app = createApp(App);
app.use(ElementPlus, { locale: zhCn });
app.use(router);
app.mount("#app");
