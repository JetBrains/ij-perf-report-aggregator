import { DataQueryConfigurator } from "../components/common/dataQuery"
import { FilterConfigurator } from "./filter"
import { HistoryStartConfigurator } from "./HistoryStartConfigurator"
import { ChartTimeRangeConfigurator, TimeRangeConfigurator } from "./TimeRangeConfigurator"

/**
 * The configurators of the dashboard for one chart with its own [historyStart], see `GroupProjectsChart.historyStart`.
 * The history start of the chart replaces the one of the dashboard, and the time range starts its x axis on that day.
 * Without [historyStart] the chart takes the configurators of the dashboard as they are.
 */
export function chartConfiguratorsOf(
  dashboardConfigurators: readonly (DataQueryConfigurator | FilterConfigurator)[],
  historyStart: string | null
): (DataQueryConfigurator | FilterConfigurator)[] {
  if (historyStart == null) {
    return [...dashboardConfigurators]
  }
  const configurators = dashboardConfigurators
    .filter((configurator) => !(configurator instanceof HistoryStartConfigurator))
    .map((configurator) => (configurator instanceof TimeRangeConfigurator ? new ChartTimeRangeConfigurator(configurator, historyStart) : configurator))
  configurators.push(new HistoryStartConfigurator(historyStart))
  return configurators
}
