import { ColdObservable } from "rxjs"
import { shareReplay } from "rxjs/share-replay"
import { switchMap } from "rxjs/switch-map"
import { shallowRef } from "vue"
import { PersistentStateManager } from "../components/common/PersistentStateManager"
import { DataQuery, DataQueryConfigurator, DataQueryExecutorConfiguration, DataQueryFilter, serializeQuery, ServerConfigurator } from "../components/common/dataQuery"
import { ComponentState, createComponentState, updateComponentState } from "./componentState"
import { configureQueryFilters, createFilterObservable, FilterConfigurator } from "./filter"
import { queryRead } from "./queryRead"
import { refToObservable, scopeSignal } from "./rxjs"

// A DimensionConfigurator's `selected` as a plain array: [] when nothing is selected, a single-element
// array for a single selection. Normalizes the string | string[] | null shape callers otherwise re-handle.
export function selectedToArray(selected: string | string[] | null | undefined): string[] {
  return selected == null ? [] : Array.isArray(selected) ? selected : [selected]
}

export class DimensionConfigurator implements DataQueryConfigurator, FilterConfigurator {
  readonly state = createComponentState()

  readonly selected = shallowRef<string | string[] | null>(null)
  readonly values = shallowRef<(string | boolean)[]>([])

  private readonly observable: Observable<string | string[] | null>

  constructor(
    readonly name: string,
    readonly multiple: boolean,
    public aliases: Map<string, string> | null = null
  ) {
    this.observable = refToObservable(this.selected, true)[shareReplay]({ bufferSize: 1, refCount: true })
  }

  createObservable(): Observable<string | string[] | null> {
    return this.observable
  }

  configureQuery(query: DataQuery, configuration: DataQueryExecutorConfiguration): boolean {
    const value = this.selected.value
    if (value == null || value.length === 0) {
      query.addFilter({ f: this.name, v: "" })
    } else {
      const filter: DataQueryFilter = { f: this.name, v: value }
      if (this.multiple && Array.isArray(value)) {
        filter.v = value[0]
        if (value.length > 1) {
          configureQueryProducer(configuration, filter, value, this.aliases)
        }
      }
      query.addFilter(filter)
    }
    return true
  }

  configureFilter(query: DataQuery): boolean {
    const value = this.selected.value
    if (value == null || value.length === 0) {
      query.addFilter({ f: this.name, v: "" })
    } else {
      query.addFilter({ f: this.name, v: value })
    }
    return true
  }
}

// Loads the distinct values of one dimension, honouring the current filters. An endpoint
// serving a different response shape for the same query payload (e.g. /api/machineGroups/)
// can be substituted for the default /api/q/.
export function loadDimension<T = string[]>(
  name: string,
  serverConfigurator: ServerConfigurator,
  filters: FilterConfigurator[],
  state: ComponentState,
  apiPath: string = "/api/q/"
): Observable<T | null> {
  const query = new DataQuery()
  query.addField({ n: name, sql: `distinct ${name}` })
  query.order = name
  query.flat = true

  const configuration = new DataQueryExecutorConfiguration()
  if (!serverConfigurator.configureQuery(query, configuration) || !configureQueryFilters(query, filters)) {
    return ColdObservable.from([null])
  }

  state.loading = true
  return queryRead<T>(serverConfigurator, `${serverConfigurator.serverUrl}${apiPath}${serverConfigurator.compressString(serializeQuery(query))}`)
}

export function dimensionConfigurator(
  name: string,
  serverConfigurator: ServerConfigurator,
  persistentStateManager: PersistentStateManager | null,
  multiple: boolean = false,
  filters: FilterConfigurator[] = [],
  customValueSort: ((a: string, b: string) => number) | null = null,
  aliases: Map<string, string> | null = null
): DimensionConfigurator {
  const configurator = new DimensionConfigurator(name, multiple, aliases)
  persistentStateManager?.add(name, configurator.selected)

  updateComponentState(
    createFilterObservable(serverConfigurator, filters)[switchMap](() => loadDimension(name, serverConfigurator, filters, configurator.state)),
    configurator.state
  ).subscribe(
    (data) => {
      if (data == null) {
        return
      }

      if (customValueSort != null) {
        data.sort(customValueSort)
      }
      configurator.values.value = data

      filterSelected(configurator, data)
    },
    { signal: scopeSignal() }
  )
  return configurator
}

export function filterSelected(configurator: DimensionConfigurator, data: string[]) {
  const selectedRef = configurator.selected
  if (data.length > 0) {
    const selected = selectedRef.value
    if (Array.isArray(selected) && selected.length > 0) {
      const filtered = selected.filter((it) => data.includes(it))
      if (filtered.length !== selected.length) {
        selectedRef.value = filtered
      }
    }
  }
}

export function configureQueryProducer(configuration: DataQueryExecutorConfiguration, filter: DataQueryFilter, values: string[], aliases: Map<string, string> | null = null): void {
  configuration.queryProducers.push({
    size(): number {
      return values.length
    },
    mutate(index: number) {
      filter.v = values[index]
    },
    getSeriesName(index: number): string {
      return aliases?.get(values[index]) ?? values[index]
    },
    getMeasureName(_index: number): string {
      return configuration.measures[0]
    },
  })
}
