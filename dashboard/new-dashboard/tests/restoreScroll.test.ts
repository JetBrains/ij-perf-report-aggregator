import { afterEach, describe, expect, it, vi } from "vitest"
import { createMemoryHistory, createRouter, START_LOCATION } from "vue-router"
import { restoreScroll } from "../../app/src/restoreScroll"

const router = createRouter({ history: createMemoryHistory(), routes: [{ path: "/:page", component: {} }] })
function route(url: string) {
  const resolved = router.resolve(url)
  return { ...resolved, name: resolved.name ?? undefined }
}

const chart = route("/dashboard#12:a")
const filtered = route("/dashboard?range=week#12:a")
const saved = { default: { left: 0, top: 2400 } }

describe("dashboard scroll restoration", () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it.each(["", "#12:a"])("keeps the viewport on query changes with hash '%s'", (hash) => {
    const scroll = vi.spyOn(window, "scrollTo").mockImplementation(() => {})
    restoreScroll(undefined, { from: route("/dashboard" + hash), to: route("/dashboard?range=week" + hash), navigationType: "push" })
    expect(scroll).not.toHaveBeenCalled()
  })

  it("restores the saved position on Back and Forward across filter changes", () => {
    const scroll = vi.spyOn(window, "scrollTo").mockImplementation(() => {})
    restoreScroll(saved, { from: filtered, to: chart, navigationType: "traverse" })
    expect(scroll).toHaveBeenCalledWith(saved.default)
  })

  it("restores the saved position on reload even with a hash", () => {
    const scroll = vi.spyOn(window, "scrollTo").mockImplementation(() => {})
    restoreScroll(saved, { from: START_LOCATION, to: chart, navigationType: "push" })
    expect(scroll).toHaveBeenCalledWith(saved.default)
  })

  it("scrolls to a repeated chart link with a CSS-sensitive ID below the header", () => {
    const scroll = vi.spyOn(window, "scrollTo").mockImplementation(() => {})
    const element = document.createElement("div")
    element.id = "12:a"
    vi.spyOn(element, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 500))
    document.body.append(element)
    try {
      restoreScroll(null, { from: chart, to: chart, navigationType: "push" })
      expect(scroll).toHaveBeenCalledWith({ top: window.scrollY + 440, behavior: "smooth" })
    } finally {
      element.remove()
    }
  })

  it("scrolls to the top on a new page", () => {
    const scroll = vi.spyOn(window, "scrollTo").mockImplementation(() => {})
    restoreScroll(undefined, { from: chart, to: route("/other"), navigationType: "push" })
    expect(scroll).toHaveBeenCalledWith({ left: 0, top: 0 })
  })
})
