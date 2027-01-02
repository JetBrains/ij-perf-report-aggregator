import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { effectScope, nextTick } from "vue"
import { ColdObservable } from "rxjs"
import { createBranchConfigurator } from "../../src/configurators/BranchConfigurator"
import { DimensionConfigurator } from "../../src/configurators/DimensionConfigurator"
import { PrivateBuildConfigurator, privateBuildConfigurator } from "../../src/configurators/PrivateBuildConfigurator"
import { createTestModeConfigurator } from "../../src/configurators/TestModeConfigurator"
import { limit, scopeSignal } from "../../src/configurators/rxjs"
import { queryRead } from "../../src/configurators/queryRead"
import { TestServerConfigurator } from "../dummy/TestServerConfigurator"

const url = "http://localhost/api/q/example"
const server = new TestServerConfigurator("test", "report")
function read() {
  return queryRead<string[][]>(server, url)
}

describe("dashboard reads", () => {
  beforeEach(() => vi.restoreAllMocks())
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  it("releases discovery subscriptions when the dashboard scope stops", () => {
    const teardown = vi.fn<() => void>()
    const source = new ColdObservable<null>((subscriber) => {
      subscriber.addTeardown(teardown)
    })
    vi.spyOn(server, "createObservable").mockReturnValue(source)
    const scope = effectScope()
    scope.run(() => {
      createBranchConfigurator(server, null)
      createTestModeConfigurator(server, null)
      privateBuildConfigurator(server, null)
    })
    expect(teardown).not.toHaveBeenCalled()
    scope.stop()
    expect(teardown).toHaveBeenCalledTimes(3)
  })

  it("keeps watching Triggered by after the first synchronously mounted chart closes", async () => {
    const filter = new PrivateBuildConfigurator()
    const first = effectScope()
    const second = effectScope()
    const received: (string | string[] | null)[] = []
    try {
      first.run(() => {
        filter.createObservable().subscribe(() => {}, { signal: scopeSignal() })
      })
      second.run(() => {
        filter.createObservable().subscribe(
          (value) => {
            received.push(value)
          },
          { signal: scopeSignal() }
        )
      })
      filter.selected.value = ["before"]
      await nextTick()
      first.stop()
      filter.selected.value = ["after"]
      await nextTick()
      expect(received).toStrictEqual([null, ["before"], ["after"]])
    } finally {
      first.stop()
      second.stop()
    }
  })

  it("reads the current selection when the last dimension subscriber left before a change", () => {
    const dimension = new DimensionConfigurator("project", false)
    const first = new AbortController()
    dimension.createObservable().subscribe(() => {}, first)
    first.abort()
    dimension.selected.value = "current"
    const next = new AbortController()
    const consume = vi.fn<(value: string | string[] | null) => void>()
    dimension.createObservable().subscribe(consume, next)
    expect(consume).toHaveBeenCalledWith("current")
    next.abort()
  })

  it("shares only concurrent reads and isolates mutable columns", async () => {
    const fetchMock = vi.fn<typeof fetch>(() => Promise.resolve(new Response('[["original"]]')))
    vi.stubGlobal("fetch", fetchMock)
    const results: string[][][] = []
    read().subscribe((data) => {
      data[0][0] = "changed"
      results.push(data)
    })
    const collect = (data: string[][]) => {
      results.push(data)
    }
    read().subscribe(collect)
    await vi.waitFor(() => {
      expect(results).toHaveLength(2)
    })
    expect(results[1]).toStrictEqual([["original"]])
    expect(fetchMock).toHaveBeenCalledTimes(1)
    read().subscribe(collect)
    await vi.waitFor(() => {
      expect(results).toHaveLength(3)
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it("keeps a shared request alive until the last cancellation and releases its key", async () => {
    const signals: AbortSignal[] = []
    vi.stubGlobal(
      "fetch",
      vi.fn(
        (_url: string, options: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            const signal = options.signal as AbortSignal
            signals.push(signal)
            signal.addEventListener("abort", () => {
              reject(new Error("cancelled"))
            })
          })
      )
    )
    const first = new AbortController()
    const second = new AbortController()
    read().subscribe(() => {}, first)
    read().subscribe(() => {}, second)
    await vi.waitFor(() => {
      expect(signals).toHaveLength(1)
    })
    first.abort()
    expect(signals[0]).toMatchObject({ aborted: false })
    second.abort()
    expect(signals[0]).toMatchObject({ aborted: true })
    const next = new AbortController()
    read().subscribe(() => {}, next)
    queryRead(server, url + "2").subscribe(() => {}, next)
    queryRead(new TestServerConfigurator("test", "report"), url).subscribe(() => {}, next)
    await vi.waitFor(() => {
      expect(signals).toHaveLength(4)
    })
    next.abort()
  })

  it("does not start a queued read after its component is destroyed", async () => {
    const fetchMock = vi.fn<typeof fetch>(() => Promise.resolve(new Response("[]")))
    vi.stubGlobal("fetch", fetchMock)
    const scope = effectScope()
    let release!: () => void
    const wait = new Promise<void>((resolve) => {
      release = resolve
    })
    const active = Array.from({ length: limit.concurrency }, () => limit(() => wait))
    try {
      scope.run(() => {
        read().subscribe(() => {}, { signal: scopeSignal() })
      })
      expect(limit.pendingCount).toBeGreaterThan(0)
      scope.stop()
    } finally {
      release()
      await Promise.all(active)
    }
    await limit(() => Promise.resolve())
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it("stops retrying a failed read when its last consumer leaves", async () => {
    vi.useFakeTimers()
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(new Response("", { status: 503 }))
      .mockResolvedValueOnce(new Response("[]"))
    vi.stubGlobal("fetch", fetchMock)
    const controller = new AbortController()
    const consume = vi.fn<(value: string[][]) => void>()
    read().subscribe(consume, controller)
    await vi.advanceTimersByTimeAsync(20)
    controller.abort()
    await vi.advanceTimersByTimeAsync(1200)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(consume).not.toHaveBeenCalled()
    read().subscribe(consume)
    await vi.advanceTimersByTimeAsync(20)
    expect(consume).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[1][1]?.headers).toBeUndefined()
  })

  it("retries once for both consumers and bypasses the backend cache", async () => {
    vi.useFakeTimers()
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(new Response("", { status: 503 }))
      .mockResolvedValueOnce(new Response("[]"))
    vi.stubGlobal("fetch", fetchMock)
    const consume = vi.fn<(value: string[][]) => void>()
    read().subscribe(consume)
    read().subscribe(consume)
    await vi.advanceTimersByTimeAsync(1100)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(fetchMock.mock.calls[1][1]?.headers).toStrictEqual({ "Cache-Control": "no-cache" })
    expect(consume).toHaveBeenCalledTimes(2)
  })
})
