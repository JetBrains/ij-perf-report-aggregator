import { ColdObservable } from "rxjs"
import { finalize } from "rxjs/finalize"
import { shareReplay } from "rxjs/share-replay"
import type { ServerConfigurator } from "../components/common/dataQuery"
import { fromFetchWithRetryAndErrorHandling } from "./rxjs"

// Scope identical JSON GETs to the dashboard's server instance. The URL includes the
// endpoint and the entire serialized query, including split order and time bounds.
const pending = new WeakMap<ServerConfigurator, Map<string, Observable<unknown>>>()

export function queryRead<T>(server: ServerConfigurator, url: string): Observable<T> {
  return new ColdObservable<T>((subscriber) => {
    let reads = pending.get(server)
    if (!reads) {
      reads = new Map()
      pending.set(server, reads)
    }
    let read = reads.get(url) as Observable<T> | undefined
    if (!read) {
      read = fromFetchWithRetryAndErrorHandling<T>(url)
        [finalize](() => {
          reads.delete(url)
        })
        [shareReplay]({ bufferSize: 1, refCount: true })
      reads.set(url, read)
    }
    read.subscribe(
      {
        // Consumers can sort, splice or scale their own columns.
        next: (value) => {
          subscriber.next(structuredClone(value))
        },
        error: (error) => {
          subscriber.error(error)
        },
        complete: () => {
          subscriber.complete()
        },
      },
      { signal: subscriber.signal }
    )
  })
}
