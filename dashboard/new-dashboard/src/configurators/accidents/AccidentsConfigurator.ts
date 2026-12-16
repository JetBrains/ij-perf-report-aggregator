import { Ref, ref } from "vue"
import { DBType } from "../../components/common/sideBar/InfoSidebar"
import { ServerWithCompressConfigurator } from "../ServerWithCompressConfigurator"
import { TimeRange } from "../TimeRangeConfigurator"
import { useUserStore } from "../../shared/useUserStore"
import { ChartMarker, IncidentApiError, IncidentsClient } from "../../components/incidents/incidentsApi"

/** The table whose lines carry the markers of quality incidents. */
export interface IncidentTable {
  db: string
  table: string
}

/** The projects and metrics of a chart's lines. */
export interface ChartLines {
  projects: string[]
  metrics: string[]
}

class AccidentFromServer {
  constructor(
    readonly id: number,
    readonly affectedTest: string,
    readonly date: string,
    readonly reason: string,
    readonly buildNumber: string,
    readonly kind: string,
    readonly stacktrace: string = "",
    readonly userName: string = ""
  ) {}
}

export enum AccidentKind {
  Regression = "Regression",
  Exception = "Exception",
  Improvement = "Improvement",
  Investigation = "Investigation",
  InferredImprovement = "InferredImprovement",
  InferredRegression = "InferredRegression",
}

export class Accident {
  constructor(
    readonly id: number,
    readonly affectedTest: string,
    readonly date: string,
    readonly reason: string,
    readonly buildNumber: string,
    readonly kind: AccidentKind,
    readonly stacktrace: string = "",
    readonly userName: string = ""
  ) {}
}

export abstract class AccidentsConfigurator {
  readonly value: Ref<Map<string, Accident[]> | undefined> = ref()
  /** The markers of quality incidents by point, set before value so that one chart update shows both. */
  readonly incidentMarkers: Ref<Map<string, ChartMarker[]>> = ref(new Map())
  protected dbType: DBType = DBType.UNKNOWN
  protected incidentTable: IncidentTable | null = null
  private lastIncidentLoad: { lines: ChartLines | undefined; timeRange: TimeRange; customRange: string } | null = null

  protected abstract getAccidentUrl(): string

  async reloadAccidentData(id: number) {
    const response = await fetch(this.getAccidentUrl() + `accidents?id=${id}`, {
      method: "GET",
      headers: {
        "Content-Type": "application/json",
      },
    })

    if (!response.ok) {
      const errorMessage = `Cannot get accident by id ${id}`
      console.error(errorMessage)
      throw new Error(errorMessage)
    }

    const accident = (await response.json()) as Accident

    const updatedMap = new Map(this.value.value)
    for (const [_, value] of updatedMap) {
      const index = value.findIndex((obj) => obj.id === accident.id)
      if (index !== -1) {
        value.splice(index, 1, accident)
      }
    }
    this.value.value = updatedMap //we need to update value in reference to trigger the change
  }

  async writeAccidentToMetaDb(date: string, affected_test: string, reason: string, build_number: string, kind: AccidentKind, stacktrace: string = "") {
    const userName = useUserStore().user?.name ?? ""
    const response = await fetch(this.getAccidentUrl() + "accidents/", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ date, affected_test, reason, build_number, kind, stacktrace, user_name: userName }),
    })

    if (!response.ok) {
      if (response.status === 409) {
        throw new Error("An accident for this test and build already exists")
      }
      throw new Error(`The accident wasn't created (HTTP ${response.status}: ${response.statusText})`)
    }
    const idString: string = await response.text()
    const id = Number(idString)
    this.value.value ??= new Map<string, Accident[]>()
    const updatedMap = new Map(this.value.value)
    updatedMap.set(`${affected_test}_${build_number}`, [new Accident(id, affected_test, date, reason, build_number, kind, stacktrace, userName)])
    this.value.value = updatedMap //we need to update value in reference to trigger the change
    return id
  }

  async removeAccidentFromMetaDb(id: number) {
    const response = await fetch(this.getAccidentUrl() + "accidents/", {
      method: "DELETE",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ id }),
    })

    if (!response.ok) {
      throw new Error("The accident wasn't deleted")
    }

    const updatedMap = new Map(this.value.value)
    for (const [key, value] of updatedMap) {
      if (value[0].id == id) {
        updatedMap.delete(key)
        break
      }
    }
    this.value.value = updatedMap //we need to update value in reference to trigger the change
  }

  public getAccidentsAroundDate(date: string): Promise<Accident[]> {
    return new Promise((resolve, reject) => {
      fetch(this.getAccidentUrl() + "accidentsAroundDate", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ date }),
      })
        .then((response) => {
          if (!response.ok) {
            throw new Error("The accidents weren't fetched")
          }
          resolve(response.json())
        })
        .catch((error: unknown) => {
          console.error(error)
          reject(new Error("The accidents around date weren't fetched"))
        })
    })
  }

  /** The build of a chart point and its keys: by project, and by project and metric. */
  private pointKeys(value: string[] | number[]): { build: string; key: string; keyWithMetric: string } {
    let build = ""
    if (this.dbType == DBType.INTELLIJ) {
      build = value[10] == 0 ? `${value[8]}.${value[9]}` : `${value[8]}.${value[9]}.${value[10]}`
    }
    if (this.dbType == DBType.INTELLIJ_DEV || this.dbType == DBType.PERF_UNIT_TESTS || this.dbType == DBType.BAZEL || this.dbType == DBType.DIOGEN) {
      build = `${value[5]}`
    }
    return { build, key: `${value[6]}_${build}`, keyWithMetric: `${value[6]}/${value[2]}_${build}` }
  }

  /** The incident markers at a chart point. */
  public getIncidentMarkers(value: string[] | number[] | null): ChartMarker[] {
    if (value == null || this.incidentMarkers.value.size === 0) return []
    return this.incidentMarkers.value.get(this.pointKeys(value).keyWithMetric) ?? []
  }

  public getAccidents(value: string[] | number[] | null): Accident[] | null {
    const accidents = this.value.value
    if (accidents != undefined && value != null) {
      const { build, key, keyWithMetric } = this.pointKeys(value)
      const buildAccident = accidents.get(`_${build}`) ?? []
      const testAccident = accidents.get(key) ?? []
      const metricAccident = accidents.get(keyWithMetric) ?? []
      return [...testAccident, ...buildAccident, ...metricAccident]
    }
    return null
  }

  combineProjectsAndMetrics(projects: string | string[] | null, measures: string | string[] | null): string[] {
    const projectAndMetrics: string[] = []
    if (projects != null && measures != null) {
      if (Array.isArray(projects)) {
        projectAndMetrics.push(...projects)
      } else {
        projectAndMetrics.push(projects)
      }

      if (Array.isArray(projects)) {
        if (Array.isArray(measures)) {
          projectAndMetrics.push(...projects.map((project) => measures.map((metric) => `${project}/${metric}`)).flat(100))
        } else {
          projectAndMetrics.push(...projects.map((project) => `${project}/${measures}`))
        }
      } else {
        if (Array.isArray(measures)) {
          projectAndMetrics.push(...measures.map((metric) => `${projects}/${metric}`))
        } else {
          projectAndMetrics.push(`${projects}/${measures}`)
        }
      }
    }
    return projectAndMetrics
  }

  protected loadAccidents(tests: string[], timeRange: TimeRange, customRange: string, lines?: ChartLines): void {
    // "custom" is selected before a range is picked; keep the current accidents until there is one
    if (timeRange === "custom" && customRange === "") {
      return
    }
    this.lastIncidentLoad = { lines, timeRange, customRange }
    Promise.all([this.getAccidentsFromMetaDb(tests, timeRange, customRange), this.fetchIncidentMarkers(lines, timeRange, customRange)])
      .then(([value, markers]) => {
        this.incidentMarkers.value = markers
        this.value.value = value
      })
      .catch((error: unknown) => {
        console.error(error)
      })
  }

  /** Reloads the incident markers of the last load, after an incident took or released a point. */
  async reloadIncidentMarkers(): Promise<void> {
    const last = this.lastIncidentLoad
    if (last == null) return
    this.incidentMarkers.value = await this.fetchIncidentMarkers(last.lines, last.timeRange, last.customRange)
  }

  /** The incident markers of the lines by point key; none without an incident table, or when the gateway is off. */
  private async fetchIncidentMarkers(lines: ChartLines | undefined, timeRange: TimeRange, customRange: string): Promise<Map<string, ChartMarker[]>> {
    const markers = new Map<string, ChartMarker[]>()
    const table = this.incidentTable
    if (table == null || lines == undefined || lines.projects.length === 0 || lines.metrics.length === 0) return markers
    try {
      const page = await new IncidentsClient().chartMarkers({ ...table, ...lines, days: rangeDays(timeRange, customRange) })
      for (const marker of page.items) {
        const build = this.dbType == DBType.INTELLIJ ? (marker.buildNumber ?? marker.buildId) : marker.buildId
        const key = `${marker.project}/${marker.metric}_${build}`
        markers.set(key, [...(markers.get(key) ?? []), marker])
      }
    } catch (error) {
      if (!(error instanceof IncidentApiError && (error.status === 404 || error.status === 401))) {
        console.error(error)
      }
    }
    return markers
  }

  private async getAccidentsFromMetaDb(tests: string[], timeRange: TimeRange, customRange: string): Promise<Map<string, Accident[]>> {
    const interval = intervalToPostgresInterval(timeRange, customRange)
    const params = tests.length === 0 ? { interval } : { interval, tests }
    try {
      const response = await fetch(ServerWithCompressConfigurator.DEFAULT_SERVER_URL + "/api/meta/getAccidents", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
        },
        body: JSON.stringify(params),
      })
      if (!response.ok) {
        throw new Error(`Failed to fetch accidents: ${response.status} ${response.statusText}`)
      }
      const data: AccidentFromServer[] = (await response.json()) as AccidentFromServer[]
      const accidents = data.map((value) => {
        return new Accident(value.id, value.affectedTest, value.date, value.reason, value.buildNumber, capitalizeFirstLetter(value.kind), value.stacktrace, value.userName)
      })
      return convertAccidentsToMap(accidents)
    } catch (error) {
      console.error(error)
      return new Map<string, Accident[]>()
    }
  }
}

function intervalToPostgresInterval(interval: TimeRange, customRange: string): string {
  const intervalMapping: Record<TimeRange, string> = {
    "1w": "7 DAYS",
    "2w": "14 DAYS",
    "1M": "1 MONTH",
    "3M": "3 MONTHS",
    "1y": "1 YEAR",
    all: "100 YEAR",
    custom: "",
  }
  if (customRange != "") {
    const delimiter = customRange.indexOf(":")
    let days = 365
    if (delimiter > 0) {
      days = getDaysDifference(customRange.slice(0, delimiter))
    }
    return days.toString() + " DAYS"
  }
  return intervalMapping[interval]
}

/** The days a time range covers, for the incident markers; at most the 400 the gateway takes. */
export function rangeDays(timeRange: TimeRange, customRange: string): number {
  if (customRange != "") {
    const delimiter = customRange.indexOf(":")
    return Math.min(400, Math.ceil(delimiter > 0 ? getDaysDifference(customRange.slice(0, delimiter)) : 365) + 1)
  }
  const days: Record<TimeRange, number> = { "1w": 7, "2w": 14, "1M": 31, "3M": 92, "1y": 366, all: 400, custom: 400 }
  return days[timeRange]
}

function getDaysDifference(dateString: string) {
  const today = new Date()
  today.setHours(0, 0, 0, 0)

  const givenDate = new Date(dateString)
  givenDate.setHours(0, 0, 0, 0)

  const differenceInTime = today.getTime() - givenDate.getTime()
  const differenceInDays = differenceInTime / (1000 * 3600 * 24)

  return Math.abs(differenceInDays)
}

/**
 * This is needed for optimization since we search for accidents on each point on the plot.
 * @param accidents
 */
function convertAccidentsToMap(accidents: Accident[]): Map<string, Accident[]> {
  const accidentsMap = new Map<string, Accident[]>()
  for (const accident of accidents) {
    const key = `${accident.affectedTest}_${accident.buildNumber}` // assuming accident has a property 'value8'
    if (accidentsMap.get(key) == null) {
      accidentsMap.set(key, [accident])
    } else {
      accidentsMap.get(key)?.push(accident)
    }
  }
  return accidentsMap
}

function capitalizeString(str: string): string {
  // Check if the string is all uppercase
  if (str === str.toUpperCase()) {
    // If all uppercase, capitalize the first letter, and make the rest lowercase
    return str.charAt(0).toUpperCase() + str.slice(1).toLowerCase()
  }

  // If not all uppercase, handle as camel case
  return str
    .replaceAll(/([a-z])([A-Z])/g, "$1 $2") // Add space before each capital in a camel case word
    .split(" ") // Split the string into words
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1).toLowerCase()) // Capitalize the first letter of each word
    .join("") // Rejoin the words without spaces
}

function capitalizeFirstLetter(str: string): AccidentKind {
  const result = capitalizeString(str)
  if (isAccidentKind(result)) {
    return result
  }
  throw new Error("Unsupported AccidentKind " + str)
}

function isAccidentKind(str: string): str is AccidentKind {
  return (Object.values(AccidentKind) as string[]).includes(str)
}
