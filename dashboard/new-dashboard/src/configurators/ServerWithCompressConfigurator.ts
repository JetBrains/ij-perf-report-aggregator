import { map } from "rxjs/map"
import { shareReplay } from "rxjs/share-replay"
import { combineLatest } from "./rxjs"
import { DataQuery, DataQueryExecutorConfiguration, serializeQuery, ServerConfigurator } from "../components/common/dataQuery"
import { getCompressor, getZstdObservable } from "../components/common/zstd"
import { dbTypeStore } from "../shared/dbTypes"
import { injectOrError, serverUrlObservableKey } from "../shared/injectionKeys"

export class ServerWithCompressConfigurator implements ServerConfigurator {
  static getDefaultServerUrl(): string {
    const hostname = window.location.hostname
    // `VITE_IJPERF_SERVER_URL=http://localhost:9044 pnpm vite serve` runs the dashboard against a local backend
    const localServer = import.meta.env["VITE_IJPERF_SERVER_URL"] as string | undefined
    if (hostname === "localhost" && localServer) {
      return localServer
    }
    if (hostname === "ij-perf-api.labs.jb.gg" || hostname === "localhost") {
      return "https://ij-perf-api.labs.jb.gg"
    }
    return "https://ij-perf.labs.jb.gg"
  }

  static readonly DEFAULT_SERVER_URL = ServerWithCompressConfigurator.getDefaultServerUrl()

  private readonly observable: Observable<null>
  private _serverUrl: string = ServerWithCompressConfigurator.DEFAULT_SERVER_URL

  constructor(
    readonly db: string,
    readonly table: string,
    serverUrlObservable: Observable<string> | null = null
  ) {
    dbTypeStore().setDbType(db)
    serverUrlObservable ??= injectOrError(serverUrlObservableKey)
    serverUrlObservable.subscribe((url) => {
      this._serverUrl = url
    })
    this.observable = combineLatest([serverUrlObservable, getZstdObservable()])
      [map](() => null)
      [shareReplay](1)
  }

  get serverUrl(): string {
    return this._serverUrl
  }

  compressString(params: string): string {
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-template-expression
    return `${getCompressor().compress(params)}`
  }

  computeQueryUrl(query: DataQuery): string {
    return `${this._serverUrl}/api/q/${this.compressString(serializeQuery(query))}`
  }

  computeSerializedQueryUrl(url: string): string {
    return `${this._serverUrl}/api/q/${this.compressString(url)}`
  }

  createObservable(): Observable<unknown> {
    return this.observable
  }

  configureQuery(query: DataQuery, _configuration: DataQueryExecutorConfiguration): boolean {
    query.db = this.db
    query.table = this.table
    return true
  }

  configureFilter(_: DataQuery): boolean {
    return true
  }
}
