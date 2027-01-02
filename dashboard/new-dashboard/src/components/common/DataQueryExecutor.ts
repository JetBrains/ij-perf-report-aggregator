import { ColdObservable } from "rxjs"
import { concat } from "rxjs/concat"
import { debounce } from "rxjs/debounce"
import { filter } from "rxjs/filter"
import { forkJoin } from "rxjs/fork-join"
import { map } from "rxjs/map"
import { shareReplay } from "rxjs/share-replay"
import { switchMap } from "rxjs/switch-map"
import { queryRead } from "../../configurators/queryRead"
import { combineLatest } from "../../configurators/rxjs"
import { DataQuery, DataQueryConfigurator, DataQueryDimension, DataQueryExecutorConfiguration, DataQueryFilter, ServerConfigurator } from "./dataQuery"
import { batchProjects, splitProjects } from "./projectBatch"

export declare type DataQueryResult = (string | number)[][][]
export declare type DataQueryConsumer = (data: DataQueryResult | null, configuration: DataQueryExecutorConfiguration, isLoading: boolean) => void

export const SERIES_NAME_SEPARATOR = " – "

interface Result {
  readonly isLoading: boolean
  readonly data: DataQueryResult | null
  readonly query: DataQuery
  readonly configuration: DataQueryExecutorConfiguration
}

export class DataQueryExecutor {
  private readonly observable: Observable<Result>

  constructor(configurators: DataQueryConfigurator[], debounceMs = 100) {
    const serverConfigurator = configurators.find((it): it is ServerConfigurator => "serverUrl" in it && "computeSerializedQueryUrl" in it) as ServerConfigurator
    this.observable = combineLatest(
      configurators.map((configurator) => {
        // combineLatest will not emit an initial value until each observable emits at least one value, so, null observer simply emits one null value
        return (configurator.createObservable() ?? ColdObservable.from([null]))[map](() => configurator)
      })
    )
      [debounce](debounceMs)
      [switchMap]((configurators) => {
        const configuration = new DataQueryExecutorConfiguration()
        const query = new DataQuery()

        for (const configurator of configurators) {
          if (!configurator.configureQuery(query, configuration)) {
            return ColdObservable.from([null])
          }
        }

        const queries = generateQueries(query, configuration)
        const mergedQueries = mergeQueries(queries, configuration)

        const loadingResult: Result = { query, configuration, data: null, isLoading: true }
        const results = loadQueries(serverConfigurator, mergedQueries, configuration)
        // pass context along with data and flatten result
        return ColdObservable.from([loadingResult])[concat]([results[map]((data): Result => ({ query, configuration, data: data.flat(1), isLoading: false }))])
      })
      [filter]((it): it is Result => it !== null)
      [shareReplay]({ bufferSize: 1, refCount: true })
  }

  subscribe(listener: DataQueryConsumer): () => void {
    const controller = new AbortController()
    this.observable.subscribe(
      ({ configuration, data, isLoading }) => {
        listener(data, configuration, isLoading)
      },
      { signal: controller.signal }
    )
    return () => {
      controller.abort()
    }
  }
}

function loadQueries(serverConfigurator: ServerConfigurator, queries: DataQuery[], configuration: DataQueryExecutorConfiguration): Observable<DataQueryResult[]> {
  const read = (request: DataQuery) => queryRead<DataQueryResult>(serverConfigurator, serverConfigurator.computeSerializedQueryUrl(JSON.stringify([request])))
  return ColdObservable[forkJoin](
    batchProjects(queries, configuration.projectBatch).map((batch) => {
      const response = read(batch.query)
      const split = batch.split
      if (!split) return response
      return response[switchMap]((data) => {
        const restored = splitProjects(batch, data)
        if (restored != null) return ColdObservable.from([restored])
        // Retry only this batch without grouping. The parent subscription
        // still owns cancellation, and the original order is preserved.
        return ColdObservable[forkJoin](split.originals.map((original) => read(original)))[map]((parts) => parts.flat(1))
      })
    })
  )
}

// https://stackoverflow.com/a/43053803
function computeCartesian<T>(input: T[][]): T[][] {
  // eslint-disable-next-line @typescript-eslint/ban-ts-comment
  // @ts-expect-error
  return input.reduce((a, b) => {
    return a.flatMap((d) => b.map((e) => [d, e].flat()))
  })
}

export function generateQueries(query: DataQuery, configuration: DataQueryExecutorConfiguration): DataQuery[] {
  let producers = configuration.queryProducers
  if (producers.length === 0) {
    producers = [
      {
        size(): number {
          return 1
        },
        getMeasureName(_index: number): string {
          return configuration.measures[0]
        },
        getSeriesName(_index: number): string {
          return configuration.measures[0]
        },
        mutate(): void {
          // the only value
        },
      },
    ]
  }

  const cartesian: number[][] =
    producers.length === 1
      ? Array.from({ length: producers[0].size() }).map((_, i) => [i])
      : computeCartesian(
          producers.map((it) => {
            return Array.from({ length: it.size() }).map((_, i) => i)
          })
        )

  let serializedQuery = []

  // https://en.wikipedia.org/wiki/Cartesian_product

  const result: DataQuery[] = []
  const last = Array.from({ length: producers.length - 1 }).map((_, i) => cartesian[0][i])
  for (const item of cartesian) {
    // each column it is a producer
    // each row it is a combination
    // each column value it is an index of producer value
    let seriesName = ""
    const measureNameParts: string[] = []
    const ownerMeasureNameParts: string[] = []
    for (const [i, index] of item.entries()) {
      const producer = producers[i]
      producer.mutate(index)
      const measureNamePart = producer.getMeasureName(index)
      measureNameParts.push(measureNamePart)
      ownerMeasureNameParts.push(producer.getOwnerMeasureName?.(index) ?? measureNamePart)

      const title = producer.getSeriesName(index)
      if (title.length > 0) {
        if (seriesName.length > 0) {
          seriesName += SERIES_NAME_SEPARATOR
        }
        seriesName += title
      }
    }

    serializedQuery.push(structuredClone(query))

    if (item.length > 1) {
      let equal = true
      for (let i = item.length - 2; i >= 0; i--) {
        if (last[i] != item[i]) {
          for (let j = 0, n = item.length - 1; j < n; j++) {
            last[j] = item[j]
          }
          equal = false
          break
        }
      }

      if (!equal) {
        result.push(...serializedQuery)
        serializedQuery = []
      }
    }

    const measureName = measureNameParts.join(SERIES_NAME_SEPARATOR)
    configuration.seriesNames.push(seriesName)
    configuration.measureNames.push(measureName)
    configuration.ownerMeasureNames.push(ownerMeasureNameParts.join(SERIES_NAME_SEPARATOR))
  }

  if (serializedQuery.length > 0) {
    result.push(...serializedQuery)
  }
  return result
}

/**
 * Returns the name of the filter that can be combined between the two queries, or null if no such filter exists.
 * If there are multiple filters that are different, returns null.
 */
function getFilterNameForMerge(query1: DataQuery, query2: DataQuery, left: string[], right: string[]): string | null {
  if (query1.filters == undefined || query2.filters == undefined) return null
  const differingFilters = query1.filters.filter((_, index) => !right.includes(left[index]))
  if (differingFilters.length !== 1) return null
  const targetFilter1 = differingFilters[0]
  const targetFilter2 = query2.filters.find((filter2) => filter2.f === targetFilter1.f)
  if (!targetFilter2 || !isFilterCanBeMerged(targetFilter1, targetFilter2, query1.fields)) return null
  if (targetFilter1.f == undefined) return null
  return targetFilter1.f
}

function filterKeys(query: DataQuery): string[] {
  return query.filters?.map((filter) => JSON.stringify(filter)) ?? []
}

function isFilterCanBeMerged(filter1: DataQueryFilter, filter2: DataQueryFilter, fields: (string | DataQueryDimension)[]): boolean {
  // Check if both filters have a field 'f' and they are equal
  if (filter1.f !== filter2.f) return false

  const filter1Value = filter1.v
  const filter2Value = filter2.v

  // Check if filter1.v and filter2.v are either strings or arrays of strings
  if (!(typeof filter1Value === "string" ? true : Array.isArray(filter1Value)) || !(typeof filter2Value === "string" ? true : Array.isArray(filter2Value))) return false

  //Check that filters are different
  if (Array.isArray(filter1Value) && Array.isArray(filter2Value) && filter1Value.length === filter2Value.length && filter1Value.every((v, i) => v === filter2Value[i])) {
    return false
  }
  if (filter1.v == filter2.v) return false

  //We only support combining filters with no operator and without sql
  if (filter1.o !== undefined || filter2.o !== undefined) return false
  if (filter1.q !== undefined || filter2.q !== undefined) return false

  //We need filter name to be present in fields to later split the data
  return fields.some((field) => (typeof field === "string" ? field === filter1.f : field.n + "." + (field.subName ?? "") === filter1.f))
}

export function mergeQueries(queries: DataQuery[], configuration: DataQueryExecutorConfiguration | null): DataQuery[] {
  if (queries.length === 1) return queries
  const resultQueries: DataQuery[] = structuredClone(queries)
  // The pair search restarts after each merge. Serialize each unchanged filter
  // once, preserving the previous JSON equality and first-match ordering.
  const keys = resultQueries.map((query) => filterKeys(query))
  const mergedIndexes = configuration == null ? null : queries.map((_, index) => [index])

  let currentFilterField: string | null = null
  for (let i = 0; i < resultQueries.length; i++) {
    for (let j = i + 1; j < resultQueries.length; j++) {
      const matchingFilterField = getFilterNameForMerge(resultQueries[i], resultQueries[j], keys[i], keys[j])
      if ((currentFilterField == null && matchingFilterField != null) || (matchingFilterField === currentFilterField && matchingFilterField != null)) {
        currentFilterField = matchingFilterField
        resultQueries[i].filters = mergeFilters(resultQueries[i].filters, resultQueries[j].filters, resultQueries[i].fields)
        keys[i] = filterKeys(resultQueries[i])
        keys.splice(j, 1)
        resultQueries.splice(j, 1) // remove the merged query
        // Track the order in which the backend will return the split results.
        if (mergedIndexes) {
          mergedIndexes[i] = [...mergedIndexes[i], ...mergedIndexes[j]]
          mergedIndexes.splice(j, 1)
        }
        // Reset indices to re-evaluate with new list
        i = -1
        break // exit the inner loop
      }
    }
  }

  if (configuration != null && mergedIndexes != null) {
    const order = mergedIndexes.flat()
    // Every name array describes the same result positions. Reorder them together so that a mean
    // cannot inherit its companion's identity when queries merge across branches or projects.
    for (const names of [configuration.seriesNames, configuration.measureNames, configuration.ownerMeasureNames]) {
      const reordered = order.map((index) => names[index])
      names.splice(0, names.length, ...reordered)
    }
  }
  return resultQueries
}

function mergeFilters(filters1: DataQueryFilter[] | undefined, filters2: DataQueryFilter[] | undefined, fields: (string | DataQueryDimension)[]): DataQueryFilter[] {
  if (!filters1 || !filters2) return filters1 ?? filters2 ?? []
  return filters1.map((filter1) => {
    const filter2 = filters2.find((f2) => isFilterCanBeMerged(filter1, f2, fields))
    //@ts-expect-error - filter1 and filter2 are strings or arrays of strings this is checked in isFilterCanBeMerged
    return filter2 ? { f: filter1.f, v: mergeValues(filter1.v, filter2.v), s: true } : filter1
  })
}

function mergeValues(value1: string | string[], value2: string | string[]): string[] {
  const array1 = Array.isArray(value1) ? value1 : [value1]
  const array2 = Array.isArray(value2) ? value2 : [value2]
  return [...new Set([...array1, ...array2])]
}
