import { START_LOCATION } from "vue-router"
import { SCROLL_RESTORATION_RESTORE_DEFAULT, ScrollRestorationContext, ScrollRestorationSessionEntry } from "vue-router/experimental"

const headerHeight = 60

export function restoreScroll(entry: ScrollRestorationSessionEntry | null | undefined, context: ScrollRestorationContext) {
  const { to, from, navigationType } = context
  if (navigationType === "push" && from !== START_LOCATION && to.path === from.path && to.hash === from.hash && to.fullPath !== from.fullPath) {
    // Filters update the query while the user is reading the same chart.
    return
  }

  const restoringPosition = entry?.default && (navigationType === "traverse" || from === START_LOCATION)
  if (to.hash && !restoringPosition) {
    // eslint-disable-next-line unicorn/prefer-query-selector -- chart IDs can contain CSS metacharacters
    const element = document.getElementById(to.hash.slice(1))
    if (element) {
      window.scrollTo({ top: element.getBoundingClientRect().top + window.scrollY - headerHeight, behavior: "smooth" })
      return
    }
  }
  SCROLL_RESTORATION_RESTORE_DEFAULT(entry, context)
}
