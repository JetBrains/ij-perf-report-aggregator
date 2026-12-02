import { defineComponent, onMounted } from "vue"
import { useScrollRestoration } from "vue-router/experimental"

/**
 * Must be rendered inside `<RouterView>`: `onRouteRendered` (used by `useScrollRestoration`) then fires once the
 * new page is displayed. Registered outside it, restore runs in `afterEach`, before the page renders.
 */
export default defineComponent({
  name: "RouteScrollRestoration",
  setup() {
    const { scroll } = useScrollRestoration()
    // onRouteRendered skips the initial navigation (the app mounts after router.isReady())
    onMounted(scroll)
    return () => null
  },
})
