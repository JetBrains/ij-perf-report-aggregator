import { createPinia } from "pinia"
import { afterEach, describe, expect, it, vi } from "vitest"
import { createApp, nextTick, shallowRef } from "vue"
import { InfoSidebarImpl } from "../../../src/components/common/sideBar/InfoSidebar"
import { DimensionConfigurator } from "../../../src/configurators/DimensionConfigurator"
import { containerKey, sidebarVmKey } from "../../../src/shared/keys"
import { dbTypeStore } from "../../../src/shared/dbTypes"
import { useDarkModeStore } from "../../../src/shared/useDarkModeStore"
import { TestServerConfigurator } from "../../dummy/TestServerConfigurator"
import type { ChartManager } from "../../../src/components/charts/ChartManager"
import LineChart from "../../../src/components/charts/LineChart.vue"

const { update, dispose } = vi.hoisted(() => ({
  update: vi.fn<(options: { dataset: { source: unknown[] }[] }) => void>(),
  dispose: vi.fn<() => void>(),
}))
vi.mock(import("../../../src/components/charts/ChartManager"), () => ({
  ChartManager: class {
    constructor(readonly chartContainer: HTMLElement) {}
    readonly chart = { on() {}, off() {}, setOption() {}, showLoading() {}, hideLoading() {}, dispatchAction() {}, isDisposed: () => false }
    updateChart = update
    dispose = dispose
  } as unknown as typeof ChartManager,
}))

const row = [[[1000], [42], ["startup"], ["d"], ["linux"], [123], ["sample"]]]

function mountChart() {
  const branch = new DimensionConfigurator("branch", false)
  branch.selected.value = "master"
  const container = document.createElement("div")
  const app = createApp(LineChart, {
    title: "Startup",
    measures: ["startup"],
    configurators: [new TestServerConfigurator("perfintDev", "clion"), branch],
  })
  app.use(createPinia())
  dbTypeStore().setDbType("perfintDev")
  app.provide(containerKey, shallowRef(container))
  app.provide(sidebarVmKey, new InfoSidebarImpl())
  app.mount(container)
  // Start the lazy chart without relying on layout in happy-dom.
  window.dispatchEvent(new Event("beforeprint"))
  return { app, branch, container }
}

describe("line chart recreation", () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.clearAllMocks()
    localStorage.clear()
  })

  it("reuses the loaded data on a theme change", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>(() => Promise.resolve(Response.json(row)))
    vi.stubGlobal("fetch", fetch)
    const { app } = mountChart()
    try {
      await vi.waitFor(() => {
        expect(update).toHaveBeenCalledTimes(1)
      })
      const initialColumns = [...update.mock.calls[0][0].dataset[0].source]
      useDarkModeStore().toggle()
      await vi.waitFor(() => {
        expect(update).toHaveBeenCalledTimes(2)
      })
      expect(fetch).toHaveBeenCalledTimes(1)
      expect(dispose).toHaveBeenCalledTimes(1)
      expect(update.mock.calls[1][0].dataset[0].source).toStrictEqual(initialColumns)
    } finally {
      app.unmount()
    }
  })

  it("keeps a pending read through recreation and aborts it on unmount", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>(() => new Promise(() => {}))
    vi.stubGlobal("fetch", fetch)
    const { app } = mountChart()
    try {
      await vi.waitFor(() => {
        expect(fetch).toHaveBeenCalledTimes(1)
      })
      useDarkModeStore().toggle()
      await nextTick()
      expect(dispose).toHaveBeenCalledTimes(1)
      expect(fetch.mock.calls[0][1]?.signal).toMatchObject({ aborted: false })
    } finally {
      app.unmount()
    }
    expect(fetch.mock.calls[0][1]?.signal).toMatchObject({ aborted: true })
  })

  it("renders a new result after an empty selection without fetching it twice", async () => {
    const fetch = vi.fn<typeof globalThis.fetch>(() => Promise.resolve(Response.json(row))).mockResolvedValueOnce(Response.json([[]]))
    vi.stubGlobal("fetch", fetch)
    const { app, branch, container } = mountChart()
    try {
      await vi.waitFor(() => {
        expect(container.textContent).toContain("Missing data")
      })
      branch.selected.value = "release"
      await vi.waitFor(() => {
        expect(dispose).toHaveBeenCalledTimes(1)
      })
      expect(update.mock.lastCall?.[0].dataset[0].source[1]).toStrictEqual([42])
      expect(container.textContent).not.toContain("Missing data")
      expect(fetch).toHaveBeenCalledTimes(2)
    } finally {
      app.unmount()
    }
  })
})
