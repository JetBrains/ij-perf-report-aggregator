import { LineChart, ScatterChart } from "echarts/charts"
import {
  DatasetComponent,
  DataZoomInsideComponent,
  DataZoomSliderComponent,
  GridComponent,
  LegendComponent,
  MarkLineComponent,
  TitleComponent,
  ToolboxComponent,
  TooltipComponent,
} from "echarts/components"
import { EChartsType, init as initChart, registerTheme, throttle, use } from "echarts/core"
import { CanvasRenderer } from "echarts/renderers"
import { ECBasicOption } from "echarts/types/dist/shared"
import { useDarkModeStore } from "../../shared/useDarkModeStore"
import { chartTheme } from "./chartTheme"

registerTheme("chalk", chartTheme)

use([
  DatasetComponent,
  ToolboxComponent,
  TooltipComponent,
  GridComponent,
  LineChart,
  ScatterChart,
  LegendComponent,
  CanvasRenderer,
  DataZoomInsideComponent,
  DataZoomSliderComponent,
  TitleComponent,
  MarkLineComponent,
])

export class ChartManager {
  readonly chart: EChartsType
  private readonly resizeObserver: ResizeObserver
  private readonly resizeContainer: HTMLElement

  constructor(
    public chartContainer: HTMLElement,
    resizeContainer: HTMLElement | null = document.body
  ) {
    this.chart = initChart(chartContainer, useDarkModeStore().darkMode ? "chalk" : "")

    this.resizeObserver = new ResizeObserver(
      throttle(() => {
        if (this.chart.isDisposed()) return
        if (this.chart.getWidth() !== chartContainer.clientWidth || this.chart.getHeight() !== chartContainer.clientHeight) {
          this.chart.resize()
        }
      }, 300)
    )
    this.resizeContainer = resizeContainer ?? document.body
    this.resizeObserver.observe(this.resizeContainer)
  }

  updateChart(options: ECBasicOption): void {
    this.chart.setOption(options, {
      replaceMerge: ["dataset", "series"],
    })
  }

  dispose(): void {
    this.resizeObserver.unobserve(this.resizeContainer)
    this.chart.dispose()
  }
}
