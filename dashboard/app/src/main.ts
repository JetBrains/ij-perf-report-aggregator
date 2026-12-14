import "@fontsource/jetbrains-mono"
import "@fontsource/inter"
import "./main.css"
import { createPinia } from "pinia"
import PrimeVue from "openvue/config"
import ToastService from "openvue/toastservice"
import Tooltip from "openvue/tooltip"
import { createApp } from "vue"
import { SCROLL_RESTORATION_CAPTURE_DEFAULT, ScrollRestoration } from "vue-router/experimental"
import App from "./App.vue"
import { restoreScroll } from "./restoreScroll"
import { createAndConfigureRouter } from "./route"
// get rid of color.png
// avoid tiff/svg/other deprecated stuff in a final build
import "../theme/primeicons.css"
import { MyPreset } from "../theme/theme"

import "../theme/button.css"
import "../theme/menubar.css"
import "../theme/misc.css"
import "../theme/select.css"
import "../theme/select-panel.css"
import "../theme/toolbar.css"

async function initApp() {
  const app = createApp(App)
  const router = createAndConfigureRouter()
  const pinia = createPinia()
  app.use(ScrollRestoration, { router, capture: SCROLL_RESTORATION_CAPTURE_DEFAULT, restore: restoreScroll })
  app.use(router)
  app.use(PrimeVue, {
    theme: {
      preset: MyPreset,
      cssLayer: {
        name: "primevue",
        order: "tailwind-base, primevue, tailwind-utilities",
      },
      options: {
        darkModeSelector: ".dark-mode",
      },
    },
  })
  app.use(ToastService)
  app.use(pinia)
  app.directive("tooltip", Tooltip)

  await router.isReady().then(() => app.mount("#app"))
}

void initApp()
