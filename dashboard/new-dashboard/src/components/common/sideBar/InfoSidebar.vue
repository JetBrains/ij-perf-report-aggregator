<template>
  <div
    v-show="vm.visible.value"
    class="infoSidebar ml-5 text-gray-500 dark:text-gray-300 relative"
  >
    <div
      class="infoSidebarContent flex flex-col gap-4 sticky top-2 border border-solid border-gray-200 dark:border-gray-700 rounded-md px-5 pt-7 pb-5 overflow-y-auto overflow-x-hidden shadow-lg bg-white dark:bg-transparent"
    >
      <div
        v-if="useScrollStore().isScrolled"
        class="sticky min-h-10"
      ></div>
      <span
        v-tooltip.left="'Close'"
        class="infoSidebar_icon absolute right-4 text-base pi pi-plus rotate-45 cursor-pointer transition duration-150 ease-out text-gray-500 hover:text-gray-800 dark:hover:text-gray-100"
        :class="useScrollStore().isScrolled ? 'top-16' : 'top-6'"
        @click="handleCloseClick"
      />

      <div class="flex gap-1.5 font-semibold text-base items-center break-all pr-7 pb-3 border-b border-gray-200 dark:border-gray-700 text-gray-800 dark:text-gray-100">
        <span
          v-if="data?.series.length == 1"
          class="w-3 h-3 rounded-full flex-none"
          :style="{ backgroundColor: data?.series[0].color }"
        />
        <span v-if="data?.series.length == 1">
          {{ data?.seriesName }}
        </span>
        <span v-else>
          {{ data?.projectName }}
        </span>
      </div>

      <TestActions :data="data" />

      <div class="flex flex-col gap-2">
        <span class="flex gap-1.5 items-center">
          <CalendarIcon class="w-4 h-4" />
          {{ data?.date }}
          <span v-if="data?.build">build {{ data?.build }}</span>
        </span>
        <span
          v-if="data?.branch"
          class="flex gap-1.5 items-center"
        >
          <BranchIcon class="w-4 h-4" />
          <span>{{ data?.branch }}</span>
        </span>
        <span
          v-if="buildCounter != null"
          class="flex gap-1.5 items-center"
        >
          <HashtagIcon class="w-4 h-4" />
          <span
            v-tooltip.left="'TeamCity build counter'"
            :class="'break-all'"
          >
            {{ buildCounter || data?.buildId }}
          </span>
        </span>
        <div
          v-if="data?.series.length == 1"
          class="flex flex-col gap-2"
        >
          <span class="flex gap-1.5 items-center">
            <ChartBarIcon class="w-4 h-4" />
            <span
              v-tooltip.left="description"
              :class="description != '' ? getURLStyle() : 'break-all'"
            >
              {{ data?.projectName }}
            </span>
          </span>
          <span
            v-if="data?.series[0].metricName"
            class="flex gap-1.5 items-center"
          >
            <BeakerIcon class="w-4 h-4" />
            <span
              v-tooltip.left="getTooltipForMetric(data?.series[0].metricName)"
              :class="metricDescription != null ? getURLStyle() : ''"
              >{{ data?.series[0].metricName }}</span
            >
          </span>

          <span
            v-if="owner"
            class="flex gap-1.5 items-center"
          >
            <UserGroupIcon class="w-4 h-4" />
            {{ owner }}
          </span>

          <span class="flex gap-1.5 items-center">
            <ClockIcon class="w-4 h-4" />
            <span
              v-tooltip.right="{
                value: getRawValueIfDifferent(data?.series[0]),
                autoHide: false,
              }"
              :class="getURLStyle()"
            >
              {{ data?.series[0].value }}
            </span>
          </span>
        </div>
        <div
          v-else
          class="flex flex-col gap-2"
        >
          <span
            v-if="sharedMetricName"
            class="flex gap-1.5 items-center"
          >
            <BeakerIcon class="w-4 h-4" />
            <span
              v-tooltip.left="getTooltipForMetric(sharedMetricName)"
              :class="metricDescription != null ? getURLStyle() : ''"
              >{{ sharedMetricName }}</span
            >
          </span>
          <div class="grid grid-cols-[repeat(3,max-content)] whitespace-nowrap gap-x-2 items-baseline leading-loose">
            <template
              v-for="item in data?.series"
              :key="item.label"
            >
              <span
                v-if="item.label"
                class="rounded-lg w-2.5 h-2.5"
                :style="{ 'background-color': item.color }"
              />
              <span v-if="item.label">{{ item.label }}</span>
              <span
                v-if="item.label"
                v-tooltip.right="{
                  value: getRawValueIfDifferent(item),
                  autoHide: false,
                }"
                class="font-mono place-self-end"
                :class="getURLStyle()"
                >{{ item.value }}</span
              >
            </template>
          </div>
        </div>

        <span
          v-if="data?.mode"
          class="flex gap-1.5 items-center"
        >
          <AdjustmentsVerticalIcon class="w-4 h-4" />
          {{ data?.mode }}
        </span>

        <span
          v-if="data?.series.length == 1 && data.deltaPrevious"
          class="flex gap-1.5 items-center"
        >
          <ArrowLeftIcon class="w-4 h-4 flex-none" />
          <span
            >{{ splitDelta(data.deltaPrevious).main
            }}<span
              v-if="splitDelta(data.deltaPrevious).percent"
              :class="getDeltaColor(data.deltaPrevious)"
            >
              ({{ splitDelta(data.deltaPrevious).percent }})</span
            ></span
          >
        </span>
        <span
          v-if="data?.series.length == 1 && data.deltaNext"
          class="flex gap-1.5 items-center"
        >
          <ArrowRightIcon class="w-4 h-4 flex-none" />
          <span
            >{{ splitDelta(data.deltaNext).main
            }}<span
              v-if="splitDelta(data.deltaNext).percent"
              :class="getDeltaColor(data.deltaNext)"
            >
              ({{ splitDelta(data.deltaNext).percent }})</span
            ></span
          >
        </span>

        <span class="flex gap-1.5 items-center">
          <ComputerDesktopIcon class="w-4 h-4" />
          {{ data?.machineName }}
        </span>

        <span
          v-if="data?.accidents && data.accidents.value && data.accidents.value.length > 0"
          class="flex gap-1.5 items-center"
        >
          <ExclamationTriangleIcon class="w-4 h-4" />
          Known events:
        </span>
        <ul
          v-if="data?.accidents"
          class="gap-1.5 ml-5 overflow-y-auto max-h-80"
        >
          <li
            v-for="accident in data?.accidents.value"
            :key="accident?.id"
          >
            <span
              v-tooltip.left="{
                value: accident.userName == '' ? null : 'Created by ' + accident.userName,
                autoHide: false,
                showDelay: 500,
              }"
              class="flex items-start justify-between gap-1.5"
            >
              <span
                class="mt-1.5 w-1.5 h-1.5 rounded-full flex-none"
                :class="accident.kind == 'Regression' || accident.kind == 'InferredRegression' ? 'bg-red-400' : 'bg-green-400'"
              />
              <!-- eslint-disable vue/no-v-html -->
              <span
                class="w-full text-gray-700 dark:text-gray-200"
                v-html="replaceToLink(accident.reason)"
              />
              <GlobeAltIcon
                v-if="accident.affectedTest == ''"
                class="w-4 h-4 flex-none"
              />
              <!-- eslint-enable -->
              <PencilSquareIcon
                class="w-4 h-4 flex-none"
                @click="editAccident(accident)"
              />
              <EyeIcon
                v-if="accident.kind == AccidentKind.Exception && accident.stacktrace.length > 0"
                class="w-4 h-4 flex-none"
                @click="() => showStacktraceModalHandler(accident)"
              />
            </span>
          </li>
        </ul>
      </div>

      <RelatedAccidents
        :data="data"
        :accidents-configurator="accidentsConfigurator"
        :in-dialog="false"
      />

      <LlmAnalysisRuns :data="data" />

      <LlmAnalysisMatches
        v-if="data"
        title="Possibly explained by"
        :build-id="data.installerId ?? data.buildId"
        :chart="{ project: data.projectName, metric: data.series[0]?.metricName, currentBuildId: String(data.buildId) }"
        collapsed
      />

      <PointIncidents :data="data" />

      <div class="flex gap-5 text-base text-primary dark:text-primary-dark">
        <a
          class="flex gap-1.5 items-center transition duration-150 ease-out hover:text-darker cursor-pointer"
          @click="getChangesUrl"
          @click.middle="getChangesUrl"
        >
          <ArrowPathIcon class="w-4 h-4" />
          Changes
        </a>
        <a
          v-tooltip.bottom="artifactsExist === false ? 'Artifacts are not available for this build' : null"
          class="flex gap-1.5 items-center transition duration-150 ease-out"
          :class="artifactsExist === false ? 'opacity-50 cursor-not-allowed line-through' : 'hover:text-darker cursor-pointer'"
          @click="async () => openArtifactsUrl(vm.data.value)"
          @click.middle="async () => openArtifactsUrl(vm.data.value)"
        >
          <ServerStackIcon class="w-4 h-4" />
          Test Artifacts
        </a>
        <a
          v-if="data?.installerUrl !== undefined"
          :href="data?.installerUrl"
          target="_blank"
          class="flex gap-1.5 items-center transition duration-150 ease-out hover:text-darker"
        >
          <ArrowDownTrayIcon class="w-4 h-4" />
          Installer
        </a>
        <a
          v-if="data?.installerId || vm.data.value?.buildId"
          class="flex gap-1.5 items-center transition duration-150 ease-out hover:text-darker cursor-pointer"
          @click="openSpaceUrl"
          @click.middle="openSpaceUrl"
        >
          <SpaceIcon class="w-4 h-4" />
          Commits
        </a>
        <a
          v-if="jaegerSupported"
          v-tooltip.bottom="'Open the test\'s opentelemetry.json in Jaeger'"
          class="flex gap-1.5 items-center transition duration-150 ease-out"
          :class="jaegerLoading ? 'opacity-50 cursor-wait' : 'hover:text-darker cursor-pointer'"
          @click="openJaegerTrace"
          @click.middle="openJaegerTrace"
        >
          <i
            class="pi text-sm"
            :class="jaegerLoading ? 'pi-spin pi-spinner' : 'pi-sitemap'"
          />
          Trace
        </a>
      </div>

      <div
        v-if="accidentsConfigurator != null || (bisectSupported && data != null)"
        class="flex gap-2 pt-3 border-t border-gray-200 dark:border-gray-700"
      >
        <Button
          v-if="accidentsConfigurator != null"
          outlined
          class="flex-1 justify-center"
          @click="createAccident()"
        >
          <ExclamationTriangleIcon class="w-4 h-4 mr-1.5" />
          Report Event
        </Button>
        <Button
          v-if="bisectSupported && data != null"
          outlined
          class="flex-1 justify-center"
          @click="showBisectDialog = true"
        >
          <BeakerIcon class="w-4 h-4 mr-1.5" />
          Bisect
        </Button>
        <Button
          v-if="llmAnalysesConfigurator.canStart(data)"
          outlined
          class="flex-1 justify-center"
          @click="showLlmAnalysisDialog = true"
        >
          <SparklesIcon class="w-4 h-4 mr-1.5" />
          Run LLM Analysis
        </Button>
      </div>
    </div>
  </div>
  <ReportMetricDialog
    v-if="showDialog"
    v-model:show-dialog="showDialog"
    v-model:create-issue="showYoutrackDialog"
    v-model:accident-to-edit="accidentToEdit"
    v-model:should-run-llm-analysis="shouldRunLlmAnalysis"
    :accidents-configurator="accidentsConfigurator"
    :llm-analyses-configurator="llmAnalysesConfigurator"
    :data="data"
  />
  <YoutrackDialog
    v-if="showYoutrackDialog"
    v-model="showYoutrackDialog"
    :accident="accidentToEdit!!"
    :data="data!!"
    :accident-configurator="accidentsConfigurator"
    :llm-analyses-configurator="llmAnalysesConfigurator"
    :timerange-configurator="timerangeConfigurator"
    :should-run-llm-analysis="shouldRunLlmAnalysis"
  />
  <StacktraceModal
    v-if="showStacktrace"
    v-model="showStacktrace"
    :accident="accidentToEdit!!"
  />
  <Suspense>
    <BisectDialog
      v-if="showBisectDialog"
      v-model:show-dialog="showBisectDialog"
      :data="data!!"
      :timerange-configurator="timerangeConfigurator"
    />
  </Suspense>
  <LlmAnalysisDialog
    v-if="showLlmAnalysisDialog"
    v-model:show-dialog="showLlmAnalysisDialog"
    :data="data!!"
    :llm-analyses-configurator="llmAnalysesConfigurator"
  />
</template>
<script setup lang="ts">
import { computed, provide, Ref, ref, watch } from "vue"
import { useRouter } from "vue-router"
import { Accident, AccidentKind } from "../../../configurators/accidents/AccidentsConfigurator"
import { LlmAnalysesConfigurator } from "../../../configurators/llmAnalyses/LlmAnalysesConfigurator"
import LlmAnalysisDialog from "../llmAnalysis/LlmAnalysisDialog.vue"
import { injectOrError, injectOrNull } from "../../../shared/injectionKeys"
import { accidentsConfiguratorKey, llmAnalysesConfiguratorKey, serverConfiguratorKey, sidebarVmKey, youtrackClientKey } from "../../../shared/keys"
import { getMetricDescription } from "../../../shared/metricsDescription"
import { checkTeamcityArtifactsExist, getJaegerTraceUrl, getTeamcityBuildCounter, getTeamcityBuildType } from "../../../util/artifacts"
import { useToast } from "openvue/usetoast"
import { replaceToLink } from "../../../util/linkReplacer"
import BranchIcon from "../BranchIcon.vue"
import SpaceIcon from "../SpaceIcon.vue"
import { useScrollListeners, useScrollStore } from "../scrollStore"
import { DataSeries, DBType, getArtifactsUrl, getSpaceUrl, InfoData, tcUrl } from "./InfoSidebar"
import RelatedAccidents from "./RelatedAccidents.vue"
import ReportMetricDialog from "./ReportMetricDialog.vue"
import TestActions from "./TestActions.vue"
import YoutrackDialog from "../youtrack/YoutrackDialog.vue"
import StacktraceModal from "./StacktraceModal.vue"
import { YoutrackClient } from "../youtrack/YoutrackClient"
import { TimeRangeConfigurator } from "../../../configurators/TimeRangeConfigurator"
import BisectDialog from "./BisectDialog.vue"
import { dbTypeStore } from "../../../shared/dbTypes"
import { computedAsync } from "@vueuse/core"
import LlmAnalysisRuns from "../llmAnalysis/LlmAnalysisRuns.vue"
import LlmAnalysisMatches from "../llmAnalysis/LlmAnalysisMatches.vue"
import PointIncidents from "../../incidents/PointIncidents.vue"

const { timerangeConfigurator } = defineProps<{
  timerangeConfigurator: TimeRangeConfigurator
}>()

const vm = injectOrError(sidebarVmKey)
const showDialog = ref(false)
const showYoutrackDialog = ref(false)
const showStacktrace = ref(false)
const showBisectDialog = ref(false)
const showLlmAnalysisDialog = ref(false)
const bisectSupported = dbTypeStore().dbType == DBType.INTELLIJ_DEV || dbTypeStore().dbType == DBType.PERF_UNIT_TESTS
const accidentToEdit: Ref<Accident | null> = ref(null)
const shouldRunLlmAnalysis = ref(false)

const buildCounter = computedAsync(async () => {
  const buildId = vm.data.value?.buildId
  if (buildId) {
    return await getTeamcityBuildCounter(buildId)
  }
  return null
}, null)

const artifactsExist = computedAsync(async () => {
  const buildId = vm.data.value?.buildId
  if (buildId) {
    return await checkTeamcityArtifactsExist(buildId)
  }
  return null
}, null)

function getRawValueIfDifferent(value: DataSeries): string | null {
  return value.value != value.rawValue.toString() ? value.rawValue.toString() : null
}

const serverConfigurator = injectOrNull(serverConfiguratorKey)

const accidentsConfigurator = injectOrNull(accidentsConfiguratorKey)

const data = computed(() => vm.data.value)

const router = useRouter()
const toast = useToast()
const llmAnalysesConfigurator = new LlmAnalysesConfigurator(serverConfigurator, router, timerangeConfigurator)
provide(llmAnalysesConfiguratorKey, llmAnalysesConfigurator)
watch(
  () => vm.data.value,
  (d) => {
    llmAnalysesConfigurator.data.value = d
  },
  { immediate: true }
)

const youtrackClient = new YoutrackClient(serverConfigurator)
provide(youtrackClientKey, youtrackClient)

const showStacktraceModalHandler = (accident: Accident) => {
  accidentToEdit.value = accident
  showStacktrace.value = true
}

function editAccident(accident: Accident) {
  showDialog.value = true
  accidentToEdit.value = accident
}

function createAccident() {
  showDialog.value = true
  accidentToEdit.value = null
}

function handleCloseClick() {
  vm.close()
}

const isPerfintDb = serverConfigurator?.db == "perfint" || serverConfigurator?.db == "perfintDev"

async function getChangesUrl() {
  if (serverConfigurator?.table == null) {
    window.open(vm.data.value?.changesUrl)
  } else if (vm.data.value?.installerId ?? vm.data.value?.buildId) {
    if (isPerfintDb) {
      const type = await getTeamcityBuildType(serverConfigurator.db, serverConfigurator.table, vm.data.value.buildId)
      window.open(`${tcUrl}buildConfiguration/${type}/${vm.data.value.buildId}?buildTab=changes`)
    } else {
      window.open(vm.data.value.changesUrl)
    }
  }
}

async function openArtifactsUrl(data: InfoData | null) {
  if (artifactsExist.value === false) return
  window.open(await getArtifactsUrl(data, serverConfigurator))
}

// opentelemetry.json is published inside logs-*.zip of perfint tests only
const jaegerSupported = isPerfintDb
const jaegerLoading = ref(false)

async function openJaegerTrace() {
  const value = vm.data.value
  if (value == null || jaegerLoading.value) return
  // open the tab within the click so the popup blocker lets it through, and navigate once the trace is in Jaeger
  const tab = window.open("", "_blank")
  if (tab != null) showJaegerLoadingPage(tab, value.projectName)
  jaegerLoading.value = true
  try {
    const url = await getJaegerTraceUrl(value.buildId, value.projectName)
    if (tab == null) {
      window.open(url)
    } else {
      tab.location.href = url
    }
  } catch (error) {
    tab?.close()
    toast.add({
      severity: "error",
      summary: "Cannot open trace in Jaeger",
      detail: error instanceof Error ? error.message : String(error),
      life: 8000,
    })
  } finally {
    jaegerLoading.value = false
  }
}

// the upload can take minutes for a large trace, so tell the user what the blank tab is waiting for
function showJaegerLoadingPage(tab: Window, projectName: string) {
  const doc = tab.document
  doc.title = "Uploading trace to Jaeger…"
  const style = doc.createElement("style")
  style.textContent = `
    :root { color-scheme: light dark; font-family: system-ui, sans-serif; }
    body { margin: 0; min-height: 100vh; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 12px; text-align: center; padding: 0 16px; }
    .spinner { width: 28px; height: 28px; border: 3px solid color-mix(in srgb, currentColor 20%, transparent); border-top-color: currentColor; border-radius: 50%; animation: spin 0.8s linear infinite; }
    .hint { opacity: 0.6; font-size: 14px; }
    @keyframes spin { to { transform: rotate(360deg); } }
  `
  const spinner = doc.createElement("div")
  spinner.className = "spinner"
  const title = doc.createElement("div")
  title.textContent = `Uploading the trace of ${projectName} to Jaeger…`
  const hint = doc.createElement("div")
  hint.className = "hint"
  hint.textContent = "Large traces can take a few minutes. This tab opens Jaeger when the trace is ready."
  doc.head.append(style)
  doc.body.append(spinner, title, hint)
}

async function openSpaceUrl() {
  const urls = await getSpaceUrl(vm.data.value, serverConfigurator)
  urls.forEach((url) => window.open(url))
}

useScrollListeners()
const description = computed(() => vm.data.value?.description.value?.description ?? "")
const owner = computed(() => vm.data.value?.owner.value ?? null)

const metricDescription = computed(() => getMetricDescription(data.value?.series[0].metricName))
// Several selected series share a chart, so on tests pages they share the measure too; the per-series
// rows show project labels, and this puts the metric they all belong to above them.
const sharedMetricName = computed(() => {
  const names = new Set(data.value?.series.map((s) => s.metricName))
  return names.size == 1 ? [...names][0] : undefined
})

function getTooltipForMetric(metricName: string | undefined) {
  const metricInfo = getMetricDescription(metricName)

  return metricInfo == null
    ? null
    : {
        value:
          metricInfo.description +
          (metricInfo.url ? "<br/><a class='text-xs underline decoration-dotted hover:no-underline' href='" + metricInfo.url + "' target='_blank'>More info</a>" : ""),
        escape: false,
        hideDelay: metricInfo.url ? 3000 : 0,
        autoHide: !metricInfo.url,
      }
}

function getURLStyle() {
  return "underline decoration-dotted hover:no-underline"
}

function getDeltaColor(delta: string): string {
  if (delta.includes("-")) return "text-red-500"
  if (delta.includes("+")) return "text-green-600"
  return ""
}

function splitDelta(delta: string): { main: string; percent: string } {
  const m = /^(.+?)\s*\(([^)]+)\)\s*$/.exec(delta)
  if (m) return { main: m[1], percent: m[2] }
  return { main: delta, percent: "" }
}
</script>
<style>
.infoSidebar {
  min-width: 350px;
  max-width: 25%;
}

.infoSidebarContent {
  max-height: calc(100vh - 2em);
}

.infoSidebar_icon::after {
  position: absolute;
  content: "";
  inset: -8px;
  transform: rotate(-45deg);
}

.extraMargin {
  margin-top: 7rem; /* Replace [HeightOfYourToolbar] with the actual height */
}

.p-splitbutton-button {
  @apply w-full;
}

.p-splitbutton-dropdown {
  border-left: 1px solid rgba(255, 255, 255, 0.3);
}
</style>
