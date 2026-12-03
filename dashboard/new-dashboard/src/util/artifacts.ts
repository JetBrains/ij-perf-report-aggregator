import { shallowRef } from "vue"
import { DataQueryExecutor } from "../components/common/DataQueryExecutor"
import { DataQuery, DataQueryConfigurator, DataQueryExecutorConfiguration, SimpleQueryProducer } from "../components/common/dataQuery"
import { ServerWithCompressConfigurator } from "../configurators/ServerWithCompressConfigurator"
import { refToObservable } from "../configurators/rxjs"

export async function getTeamcityBuildCounter(buildId: number): Promise<string | null> {
  try {
    const response = await fetch(`${ServerWithCompressConfigurator.DEFAULT_SERVER_URL}/api/meta/teamcity/buildCounter?buildId=${encodeURIComponent(buildId.toString())}`)
    if (!response.ok) {
      console.log(`Failed to fetch TeamCity build counter: ${response.status} - ${await response.text()}`)
      return null
    }
    return await response.text()
  } catch (error) {
    console.log("Error fetching TeamCity build counter:", error)
    return null
  }
}

export async function checkTeamcityArtifactsExist(buildId: number): Promise<boolean | null> {
  try {
    const response = await fetch(`${ServerWithCompressConfigurator.DEFAULT_SERVER_URL}/api/meta/teamcity/artifactsExist?buildId=${encodeURIComponent(buildId.toString())}`)
    if (!response.ok) {
      console.log(`Failed to check artifacts existence: ${response.status} - ${await response.text()}`)
      return null
    }
    const data = (await response.json()) as { hasArtifacts: boolean }
    return data.hasArtifacts
  } catch (error) {
    console.log("Error checking artifacts existence:", error)
    return null
  }
}

export function getTeamcityBuildType(db: string, table: string, id: number): Promise<string | null> {
  return new Promise((resolve, _) => {
    const serverUrlObservable = refToObservable(shallowRef(ServerWithCompressConfigurator.DEFAULT_SERVER_URL))

    new DataQueryExecutor([
      new ServerWithCompressConfigurator(db, table, serverUrlObservable),
      new (class implements DataQueryConfigurator {
        configureQuery(query: DataQuery, configuration: DataQueryExecutorConfiguration): boolean {
          configuration.queryProducers.push(new SimpleQueryProducer())
          query.addField({ n: "tc_build_type" })
          query.addFilter({ f: "tc_build_id", v: id })
          query.order = "tc_build_id"
          return true
        }

        createObservable(): Observable<unknown> | null {
          return null
        }
      })(),
    ]).subscribe((data, _configuration, isLoading) => {
      if (isLoading || data == null) {
        return
      }
      const changes = data.flat(3)[0]
      if (typeof changes === "string") {
        resolve(changes)
      } else {
        resolve(null)
      }
    })
  })
}

//The backend pushes the test's opentelemetry.json from TeamCity to Jaeger and returns a link to the trace.
export async function getJaegerTraceUrl(buildId: number, projectName: string): Promise<string> {
  const response = await fetch(`${ServerWithCompressConfigurator.DEFAULT_SERVER_URL}/api/meta/teamcity/jaegerTrace`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ buildId, projectName }),
  })
  if (!response.ok) {
    const message = await response.text()
    throw new Error(message.trim() || `${response.status} ${response.statusText}`)
  }
  const data = (await response.json()) as { url: string }
  return data.url
}
