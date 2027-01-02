<template>
  <div
    :id="anchor"
    class="flex flex-col gap-y-2.5 py-3 px-5 border border-solid rounded-md mb-2"
  >
    <h3
      class="m-0 flex items-center"
      @mouseover="labelHovered = true"
      @mouseleave="labelHovered = false"
    >
      {{ title + (yAxisScale === "log" ? " (log scale)" : "") + (settingStore.scaling ? " (scaled)" : "") + (settingStore.removeOutliers ? " (outliers removed)" : "") }}&nbsp;
      <i
        v-if="infoEntries.some((entry) => entry.description)"
        role="button"
        tabindex="0"
        aria-label="Show metric details"
        :aria-expanded="infoOpen"
        class="pi pi-info-circle text-sm cursor-pointer"
        @click="toggleInfo"
        @keydown.enter="toggleInfo"
        @keydown.space.prevent="toggleInfo"
      />
      <a
        v-show="labelHovered"
        :href="'#' + anchor"
        class="ml-2"
      >
        <LinkIcon class="w-4 h-4" />
      </a>
      <span class="ml-auto flex items-center">
        <span
          v-if="!hasData"
          class="text-sm text-gray-500"
        >
          Missing data. Please check selectors: machine, branch, time range
        </span>
        <span
          v-if="canBeClosed"
          class="text-sm pi pi-plus rotate-45 cursor-pointer transition"
          @click="closeChart"
        />
      </span>
    </h3>
    <Popover
      ref="infoPanel"
      append-to="body"
      @show="infoOpen = true"
      @hide="infoOpen = false"
    >
      <div class="flex flex-col gap-1 text-sm w-fit max-w-md">
        <template
          v-for="(entry, index) in infoEntries"
          :key="index"
        >
          <hr
            v-if="index > 0"
            class="my-2 w-full border-gray-300 dark:border-gray-500"
          />
          <span
            v-for="label in entry.labels"
            :key="label"
            class="font-semibold whitespace-nowrap"
            >{{ label }}</span
          >
          <hr class="my-1 w-full border-gray-200 dark:border-gray-600" />
          <span v-if="entry.description">{{ entry.description }}</span>
          <span class="text-xs opacity-80">unit: {{ entry.unit }}</span>
          <span
            v-if="describeBetterDirection(entry.betterDirection)"
            class="text-xs opacity-80"
            >{{ describeBetterDirection(entry.betterDirection)?.arrow }} {{ describeBetterDirection(entry.betterDirection)?.label }}</span
          >
          <a
            v-if="entry.url"
            :href="entry.url"
            target="_blank"
            rel="noopener"
            class="mt-1 text-xs underline decoration-dotted hover:no-underline"
            >Open documentation ↗</a
          >
        </template>
      </div>
    </Popover>
    <div
      v-if="hasData"
      ref="chartElement"
      :style="{ height: `${chartHeight}px` }"
    />
  </div>
</template>
<script setup lang="ts">
import { useElementVisibility } from "@vueuse/core"
import { computed, inject, onMounted, onUnmounted, ref, Ref, useTemplateRef, watch } from "vue"
import { PopoverMethods } from "openvue/popover"
import { PredefinedMeasureConfigurator, TooltipTrigger } from "../../configurators/MeasureConfigurator"
import { FilterConfigurator } from "../../configurators/filter"
import { injectOrError, reportInfoProviderKey } from "../../shared/injectionKeys"
import { accidentsConfiguratorKey, containerKey, sidebarVmKey } from "../../shared/keys"
import { DataQueryExecutor } from "../common/DataQueryExecutor"
import { ChartType, DEFAULT_LINE_CHART_HEIGHT, ValueUnit } from "../common/chart"
import { DataQuery, DataQueryConfigurator, DataQueryExecutorConfiguration } from "../common/dataQuery"
import { useSettingsStore } from "../settings/settingsStore"
import { BetterDirection, ChangeCriteria, DEFAULT_CHANGE_CRITERIA } from "../../shared/changeDetector/algorithm"
import { measureNameToLabel } from "../../shared/metricsMapping"
import { getMetricDescription } from "../../shared/metricsDescription"
import { SeriesNameConfigurator } from "../../configurators/SeriesNameConfigurator"
import { ChartManager } from "./ChartManager"
import { LineChartVM } from "./LineChartVM"
import { metricInfoEntries } from "./metricInfoEntries"
import { YAxisScale } from "./yAxisScale"
import { useSelectedPointStore } from "../../shared/selectedPointStore"
import { useDarkModeStore } from "../../shared/useDarkModeStore"

interface LineChartProps {
  title: string
  measures: string[]
  configurators: (DataQueryConfigurator | FilterConfigurator)[]
  skipZeroValues?: boolean
  chartType?: ChartType
  valueUnit?: ValueUnit
  tooltipTrigger?: TooltipTrigger
  legendFormatter?: (name: string) => string
  withMeasureName?: boolean
  canBeClosed?: boolean
  description?: string
  betterDirection?: BetterDirection
  yAxisScale?: YAxisScale
  stackedMeasures?: string[]
  /** When a detected change point counts as a change; the default keeps the thresholds for IDE metrics. */
  changeCriteria?: ChangeCriteria
}

const {
  title,
  measures,
  configurators,
  skipZeroValues = true,
  chartType = "line",
  valueUnit = "auto",
  tooltipTrigger = "item",
  legendFormatter = (name: string) => name,
  withMeasureName = false,
  canBeClosed = false,
  description,
  betterDirection: betterDirectionProp,
  yAxisScale = "linear",
  stackedMeasures = [],
  changeCriteria = DEFAULT_CHANGE_CRITERIA,
} = defineProps<LineChartProps>()

// The trend-direction rule follows the first measure; the matching prop stays an override so a chart can still state
// a context-specific direction.
const metricInfo = computed(() => getMetricDescription(measures[0]))
const resolvedBetterDirection = computed<BetterDirection>(() => betterDirectionProp ?? metricInfo.value?.betterDirection ?? "lower")

const valueUnitFromMeasure: Ref<ValueUnit> = computed(() => {
  if (measures.every((m) => m.endsWith(".ms"))) {
    return "ms"
  } else if (measures.every((m) => m.endsWith(".ns"))) {
    return "ns"
  }
  return valueUnit
})

function describeBetterDirection(direction: BetterDirection): { arrow: string; label: string } | null {
  switch (direction) {
    case "higher":
      return { arrow: "↑", label: "Higher is better" }
    case "lower":
      return { arrow: "↓", label: "Lower is better" }
    case "stable":
      return { arrow: "→", label: "Should stay stable" }
    // "none": changes are detected but never judged good or bad, so no direction is shown
    case "none":
      return null
  }
}

// The structured info popup binds these directly in the template, so the panel content stays a real Vue
// tree (reactive, escaped, keyboard-reachable) rather than an injected HTML string.
// The popup names the measures as the legend does (LineChartVM.renderChart).
const infoEntries = computed(() =>
  metricInfoEntries(measures, {
    description,
    betterDirection: betterDirectionProp,
    valueUnit: valueUnitFromMeasure.value,
    label: (measure) => (legendFormatter("test") == "" ? measureNameToLabel(measure) : legendFormatter(measureNameToLabel(measure))),
  })
)

// A Popover (not a tooltip) holds the doc link: it is dismissable, so it stays open until the user clicks
// away or presses Escape, which lets the link be clicked. toggle(event) aligns it to the clicked icon.
const infoPanel = useTemplateRef<PopoverMethods>("infoPanel")
const infoOpen = ref(false)
function toggleInfo(event: Event) {
  infoPanel.value?.toggle(event)
}

const anchor = computed(() => {
  return title.replaceAll(/[^\dA-Za-z]/g, "")
})

const settingStore = useSettingsStore()

const accidentsConfigurator = inject(accidentsConfiguratorKey, null)
const chartElement = useTemplateRef<HTMLElement>("chartElement")

// IntersectionObserver resolves percentage margins against width, not height.
const chartIsVisible = useElementVisibility(chartElement, { rootMargin: `${Math.round(window.innerHeight / 2)}px 0px` })

const skipZeroValuesRef = computed(() => {
  return skipZeroValues
})
const reportInfoProvider = inject(reportInfoProviderKey, null)

const labelHovered = ref(false)
const hasData = ref(true)
const previousHasData = ref(true)

const infoFieldsConfigurator =
  reportInfoProvider && reportInfoProvider.infoFields.length > 0
    ? {
        createObservable() {
          return null
        },
        configureQuery(query: DataQuery, _configuration: DataQueryExecutorConfiguration): boolean {
          for (const infoField of reportInfoProvider.infoFields) {
            query.addField(infoField)
          }
          return true
        },
      }
    : null

const container = injectOrError(containerKey)
const sidebarVm = injectOrError(sidebarVmKey)

let chartVm: LineChartVM | null = null
let unsubscribe: (() => void) | null = null

const measuresRef: Ref<string[]> = computed(() => {
  return measures
})

const measureConfigurator = new PredefinedMeasureConfigurator(
  measuresRef,
  skipZeroValuesRef,
  chartType,
  valueUnitFromMeasure.value,
  {
    showSymbol: false,
  },
  accidentsConfigurator,
  tooltipTrigger,
  resolvedBetterDirection.value,
  true,
  stackedMeasures,
  changeCriteria
)

const lineConfigurators = [...configurators, measureConfigurator, infoFieldsConfigurator]
if (withMeasureName) {
  lineConfigurators.push(new SeriesNameConfigurator(measuresRef.value[0]))
}

// The measures are predefined. Coalesce same-tick filter updates without
// waiting for the interactive metric selector's discovery debounce.
const dataQueryExecutor = new DataQueryExecutor(
  lineConfigurators.filter((item): item is DataQueryConfigurator => item != null),
  0
)

useDarkModeStore().$subscribe(() => {
  if (chartVm != null) createChart()
})

function createChart() {
  if (!chartElement.value) return

  // ECharts needs the old instance disposed before reusing its DOM node.
  // Keep the query subscribed until the new VM receives the current result.
  const unsubscribePrevious = unsubscribe
  try {
    chartVm?.dispose()
    const chartManager = new ChartManager(chartElement.value, container.value)
    chartVm = new LineChartVM(
      chartManager,
      dataQueryExecutor,
      valueUnitFromMeasure.value,
      measures,
      accidentsConfigurator,
      legendFormatter,
      title,
      yAxisScale,
      (hasDataValue: boolean) => {
        // If transitioning from no data to having data, recreate the chart, otherwise empty chart is shown
        if (!previousHasData.value && hasDataValue) {
          setTimeout(() => {
            createChart()
          }, 0)
        }
        hasData.value = hasDataValue
        previousHasData.value = hasDataValue
      }
    )
    chartVm.enableSidebarAutoOpen({
      sidebarVm,
      valueUnit: valueUnitFromMeasure.value,
      accidentsConfigurator,
    })
    unsubscribe = chartVm.subscribe()
    chartManager.chart.on("click", chartVm.getOnClickHandler(sidebarVm, chartManager, valueUnitFromMeasure.value, accidentsConfigurator))
  } finally {
    unsubscribePrevious?.()
  }
}

const emit = defineEmits<{
  chartClosed: [measures: string[]]
}>()

function closeChart() {
  emit("chartClosed", measuresRef.value)
}

// Keep the title, anchor and reserved chart height in the document. A point
// link can target any series, so it still needs the dashboard-wide search.
const selectedPointStore = useSelectedPointStore()
function ensureChart() {
  if (chartVm == null) createChart()
}

onMounted(() => {
  if (selectedPointStore.selectedPoint || !("IntersectionObserver" in window)) {
    ensureChart()
  } else {
    watch(
      chartIsVisible,
      (visible) => {
        if (visible) ensureChart()
      },
      { immediate: true }
    )
  }
  window.addEventListener("beforeprint", ensureChart)
})

onUnmounted(() => {
  window.removeEventListener("beforeprint", ensureChart)
  unsubscribe?.()
  chartVm?.dispose()
})

const chartHeight = DEFAULT_LINE_CHART_HEIGHT
</script>
