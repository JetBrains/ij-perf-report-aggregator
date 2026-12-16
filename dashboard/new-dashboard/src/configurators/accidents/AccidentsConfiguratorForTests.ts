import { Ref } from "vue"
import { TimeRangeConfigurator } from "../TimeRangeConfigurator"
import { dbTypeStore } from "../../shared/dbTypes"
import { combineLatest, refToObservable } from "../rxjs"
import { AccidentsConfigurator, IncidentTable } from "./AccidentsConfigurator"

function asList(value: string | string[] | null): string[] {
  if (value == null) return []
  return Array.isArray(value) ? value : [value]
}

export class AccidentsConfiguratorForTests extends AccidentsConfigurator {
  constructor(
    private readonly serverUrl: string,
    projects: Ref<string | string[] | null>,
    metrics: Ref<string[] | string | null>,
    timeRangeConfigurator: TimeRangeConfigurator,
    incidentTable: IncidentTable | null = null
  ) {
    super()
    this.dbType = dbTypeStore().dbType
    this.incidentTable = incidentTable
    combineLatest([refToObservable(projects), refToObservable(metrics), timeRangeConfigurator.createObservable()]).subscribe(([projects, measures, [timeRange, customRange]]) => {
      const projectAndMetrics = this.combineProjectsAndMetrics(projects, measures)
      this.loadAccidents(projectAndMetrics, timeRange, customRange, { projects: asList(projects), metrics: asList(measures) })
    })
  }

  protected getAccidentUrl(): string {
    return this.serverUrl + "/api/meta/"
  }
}
