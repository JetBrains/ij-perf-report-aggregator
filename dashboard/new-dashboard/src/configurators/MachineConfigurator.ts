import { deepEqual } from "fast-equals"
import { distinctUntilChanged } from "rxjs/distinct-until-changed"
import { shareReplay } from "rxjs/share-replay"
import { switchMap } from "rxjs/switch-map"
import { shallowRef } from "vue"
import { PersistentStateManager } from "../components/common/PersistentStateManager"
import { DataQuery, DataQueryConfigurator, DataQueryExecutorConfiguration, DataQueryFilter, ServerConfigurator, toArray } from "../components/common/dataQuery"
import { createComponentState, updateComponentState } from "./componentState"
import { loadDimension } from "./DimensionConfigurator"
import { createFilterObservable, FilterConfigurator } from "./filter"
import { combineLatest, refToObservable, scopeSignal } from "./rxjs"

export class MachineConfigurator implements DataQueryConfigurator, FilterConfigurator {
  readonly selected = shallowRef<string[]>([])
  readonly values = shallowRef<GroupedDimensionValue[]>([])

  private readonly observable: Observable<unknown>
  readonly state = createComponentState()
  private readonly groupNameToItem = new Map<string, GroupedDimensionValue>()

  readonly filters = shallowRef<FilterConfigurator[]>([])

  constructor(
    serverConfigurator: ServerConfigurator,
    persistentStateManager?: PersistentStateManager,
    initialFilters: FilterConfigurator[] = [],
    readonly multiple: boolean = true,
    predefinedMachines?: string[]
  ) {
    const name = "machine"
    persistentStateManager?.add(name, this.selected, (it) => toArray(it as never))
    if (predefinedMachines) {
      this.selected.value = predefinedMachines
    }

    this.filters.value = initialFilters
    const filterObservable = refToObservable(this.filters)
      [switchMap]((currentFilters) => {
        return createFilterObservable(serverConfigurator, currentFilters)
      })
      [shareReplay]({ bufferSize: 1, refCount: true })

    const listObservable = updateComponentState(
      filterObservable[switchMap](() => {
        // The same distinct-machine query as any dimension, but answered by /api/machineGroups/
        // with the agents already bucketed into hardware-class groups by the backend (the sole
        // owner of the grouping — see pkg/machine).
        return loadDimension<MachineGroupResponseItem[]>(name, serverConfigurator, this.filters.value, this.state, "/api/machineGroups/")
      }),
      this.state
    )[shareReplay]({ bufferSize: 1, refCount: true })

    listObservable.subscribe(
      (data) => {
        if (data == null) {
          return
        }

        this.groupNameToItem.clear()
        this.values.value = this.buildGroups(data)
        void this.normalizeSelectionToGroups(serverConfigurator)
      },
      { signal: scopeSignal() }
    )

    // selected value may be a group name, so, we must re-execute query on machine list update
    this.observable = combineLatest([refToObservable(this.selected, true), listObservable])[distinctUntilChanged](deepEqual)
  }

  updateFilters(newFilters: FilterConfigurator[]) {
    this.filters.value = newFilters
  }

  createObservable(): Observable<unknown> {
    return this.observable
  }

  // Drilldown links may carry a raw agent name in the selection; map it to its hardware-class
  // group so the dropdown highlights the group and the chart queries the whole class. The
  // backend owns the mapping — the group is not derivable from the loaded (filtered) member
  // lists, which may not contain that exact ephemeral instance.
  private async normalizeSelectionToGroups(serverConfigurator: ServerConfigurator): Promise<void> {
    const selected = this.selected.value
    const groupNames = new Set(this.values.value.map((group) => group.value))
    // Map any raw agent to its group — a single agent is never a meaningful comparison unit.
    const unresolved = selected.filter((value) => !groupNames.has(value))
    if (unresolved.length === 0) {
      return
    }

    const resolved = await Promise.all(unresolved.map((value) => fetchMachineGroup(serverConfigurator, value)))
    // Selection may have changed while the lookup was in flight; don't clobber the newer choice.
    if (!deepEqual(this.selected.value, selected)) {
      return
    }
    const rawToGroup = new Map(unresolved.map((value, index) => [value, resolved[index]]))
    const next = [
      ...new Set(
        selected.map((value) => {
          // Skip "Unknown" (the backend's catch-all): rewriting to it would persist and lose the selection.
          const group = rawToGroup.get(value)
          return group != null && group !== "Unknown" && groupNames.has(group) ? group : value
        })
      ),
    ]
    if (!deepEqual(next, selected)) {
      this.selected.value = next
    }
  }

  private buildGroups(data: MachineGroupResponseItem[]): GroupedDimensionValue[] {
    const grouped: GroupedDimensionValue[] = []
    for (const { group, machines, predicate } of data) {
      const item: GroupedDimensionValue = {
        value: group,
        children: machines.map((value) => ({ value })),
        icon: this.getIcons(group),
        predicate,
      }
      this.groupNameToItem.set(group, item)
      grouped.push(item)
    }
    grouped.sort((a, b) => a.value.localeCompare(b.value))
    return grouped
  }

  private getIcons(groupName: string): string {
    const name = groupName.toLowerCase()
    if (name.startsWith("linux")) {
      return "pi icon-linux"
    } else if (isMacMachine(groupName)) {
      return "pi pi-apple"
    }
    return "pi pi-microsoft"
  }

  configureQuery(query: DataQuery, configuration: DataQueryExecutorConfiguration): boolean {
    const selected = this.selected.value
    if (selected.length === 0) {
      console.debug("machine is not configured")
      return false
    }

    if (!this.multiple) {
      this.configureQueryAsFilter(selected, query)
      return true
    }

    const groupNameToItem = this.groupNameToItem

    const values: string[] = []
    const filter: DataQueryFilter = { f: "machine", v: values }
    query.addFilter(filter)
    configuration.queryProducers.push({
      size(): number {
        return selected.length
      },

      mutate(index: number): void {
        const value = selected[index]
        const groupItem = groupNameToItem.get(value)
        values.length = 0
        filter.v = values
        filter.q = undefined
        if (groupItem == null) {
          // a raw machine name (e.g. from a drilldown link)
          values.push(value)
        } else if (groupItem.predicate) {
          // The backend renders the class predicate from the grouping rule itself — exact for
          // groups mixing name stems, and stable as agents churn (unlike a members-derived prefix).
          filter.v = undefined
          filter.q = groupItem.predicate
        } else if (groupItem.children != null) {
          // group without a rule predicate (the Unknown bucket): filter by the member list
          for (const child of groupItem.children) {
            values.push(child.value)
          }
          values.sort()
        }
      },

      getSeriesName(index: number): string {
        return selected.length > 1 ? selected[index] : ""
      },

      getMeasureName(index: number): string {
        return selected[index]
      },
    })
    return true
  }

  configureFilter(query: DataQuery): boolean {
    const value = this.selected.value
    if (value.length === 0) {
      return false
    }

    this.configureQueryAsFilter(value, query)
    return true
  }

  private configureQueryAsFilter(selected: string[], query: DataQuery) {
    // When every selected group carries a backend-rendered predicate, combine them into one
    // exact disjunction. Raw names and predicate-less groups (the Unknown bucket) keep the
    // member-list form below — merging the two shapes into a single filter would require
    // client-side SQL quoting of machine names.
    const predicates: string[] = []
    let allHavePredicates = true
    for (const value of selected) {
      const groupItem = this.groupNameToItem.get(value)
      if (groupItem?.predicate) {
        predicates.push(groupItem.predicate)
      } else {
        allHavePredicates = false
      }
    }
    if (allHavePredicates && predicates.length > 0) {
      query.addFilter({ f: "machine", q: predicates.join(" or machine ") })
      return
    }

    const values = this.getSelectedValues(selected)

    if (values.length > 0) {
      // stable order of fields in query (caching)
      values.sort()
      query.addFilter({ f: "machine", v: values })
    }
  }

  private getSelectedValues(selected: string[]) {
    const values: string[] = []
    for (const value of selected) {
      const groupItem = this.groupNameToItem.get(value)
      if (groupItem == null) {
        values.push(value)
      } else {
        // it's group
        // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
        for (const child of groupItem.children!) {
          values.push(child.value)
        }
      }
    }
    return values
  }
}

// Whether a machine belongs to a Mac hardware class. Matches the group name the backend renders
// ("Mac Cidr Performance", "Apple M4 Pro (13 vCPU, 64 GB)", "macMini 2018") and also a raw agent
// name ("intellij-macos-perf-eqx-147911"), which a drilldown link may still carry in the selection.
export function isMacMachine(name: string): boolean {
  const lower = name.toLowerCase()
  return lower.startsWith("mac") || lower.startsWith("apple") || lower.includes("macos")
}

export interface GroupedDimensionValue {
  value: string
  children?: GroupedDimensionValue[]
  icon?: string
  // /api/q filter suffix ({f: "machine", q: <predicate>}) selecting exactly this hardware
  // class, rendered by the backend from the grouping rule. Absent for rule-less groups
  // (the Unknown bucket), which are filtered by their member list instead.
  predicate?: string
}

interface MachineGroupResponseItem {
  group: string
  machines: string[]
  predicate?: string
}

// Resolves a single raw agent name to its hardware-class group via the backend (the sole owner
// of the mapping). Falls back to the given name on error.
const groupLookups = new WeakMap<ServerConfigurator, Map<string, Promise<string>>>()

function fetchMachineGroup(serverConfigurator: ServerConfigurator, machineName: string): Promise<string> {
  let pending = groupLookups.get(serverConfigurator)
  if (!pending) {
    pending = new Map()
    groupLookups.set(serverConfigurator, pending)
  }
  const url = `${serverConfigurator.serverUrl}/api/machineGroup?machine=${encodeURIComponent(machineName)}`
  let lookup = pending.get(url)
  if (!lookup) {
    lookup = lookupMachineGroup(url, machineName).finally(() => {
      pending.delete(url)
    })
    pending.set(url, lookup)
  }
  return lookup
}

async function lookupMachineGroup(url: string, machineName: string): Promise<string> {
  try {
    const response = await fetch(url)
    const parsed = (await response.json()) as { group: string }
    return parsed.group
  } catch {
    return machineName
  }
}
