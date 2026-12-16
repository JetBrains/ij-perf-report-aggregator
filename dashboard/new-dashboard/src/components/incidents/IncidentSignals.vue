<template>
  <section class="flex flex-col gap-1.5">
    <h2 class="font-semibold">What changed</h2>
    <div class="flex flex-col divide-y divide-gray-200 rounded border border-gray-200 dark:divide-gray-700 dark:border-gray-700">
      <div
        v-for="link in incident.links"
        :key="link.linkId"
        class="flex flex-col gap-1 px-3 py-2"
      >
        <div
          v-if="link.observation"
          class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3"
        >
          <span class="min-w-0 truncate">
            <span class="font-medium">{{ link.observation.point.series.project }} · {{ link.observation.point.series.metric }}</span>
            <span class="text-gray-500 dark:text-gray-400">
              · {{ link.observation.point.series.branch }} · {{ link.observation.point.series.machine }}{{ link.role === "PRIMARY" ? "" : ` · ${link.role.toLowerCase()}` }}</span
            >
          </span>
          <span class="flex items-center gap-3 whitespace-nowrap">
            <span
              v-tooltip.top="details(link.observation)"
              :class="deltaClass(link.observation)"
              >{{ change(link.observation) }}</span
            >
            <a
              :href="chartHref(link.observation.chartUrl)"
              class="text-primary dark:text-primary-dark"
              >Chart</a
            >
            <button
              v-if="link.role !== 'PRIMARY' && incident.summary.status !== 'RESOLVED'"
              v-tooltip.left="'Remove this point from the incident'"
              class="pi pi-times text-xs text-gray-400 hover:text-gray-700 dark:hover:text-gray-200"
              @click="emit('detach', link.linkId)"
            />
          </span>
        </div>
        <span v-else>{{ link.signal.type.toLowerCase().replaceAll("_", " ") }}</span>
        <span
          v-if="checkOf(link.linkId)"
          class="text-xs text-gray-500 dark:text-gray-400"
          >{{ checkText(link.linkId) }}</span
        >
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { formatDelta, formatValue, Incident, Observation } from "./incidentsApi"

const { incident } = defineProps<{ incident: Incident }>()
const emit = defineEmits<{ detach: [linkId: string] }>()

function checkOf(linkId: string) {
  return incident.checks?.find((check) => check.linkId === linkId)
}

function change(o: Observation): string {
  const unit = o.point.series.unit
  if (o.before == undefined) return formatValue(o.after.value, unit)
  return `${formatValue(o.before.value, unit)} → ${formatValue(o.after.value, unit)}  ${formatDelta(o.before.value, o.after.value, unit)?.replace(/^.*\((.*)\)$/, "$1") ?? ""}`
}

function deltaClass(o: Observation): string {
  if (o.kind === "REGRESSION") return "text-red-600 dark:text-red-400"
  if (o.kind === "IMPROVEMENT") return "text-green-600 dark:text-green-400"
  return ""
}

/** Everything the row leaves out: the builds, sample sizes, statistic and who found the point. */
function details(o: Observation): string {
  const unit = o.point.series.unit
  const builds = o.previousRun ? `builds ${o.previousRun.buildId} → ${o.point.run.buildId}` : `build ${o.point.run.buildId}`
  const samples = o.before ? `n = ${o.before.n} → ${o.after.n}` : `n = ${o.after.n}`
  const delta = o.before ? `, ${formatDelta(o.before.value, o.after.value, unit)}` : ""
  return `${builds} on ${o.point.run.observedAt.slice(0, 10)}${delta}; ${o.point.series.statistic}, ${samples}; ${o.source === "DETECTOR" ? "found by the detector" : "added by hand"}`
}

function checkText(linkId: string): string {
  const check = checkOf(linkId)
  if (check == undefined) return ""
  const state: Record<string, string> = { PENDING: "waiting for runs", PASSED: "passed", FAILED: "failed", UNKNOWN: "unknown" }
  const runs = `${check.eligible} of ${check.required} runs recovered`
  return `Recovery check ${state[check.state] ?? check.state.toLowerCase()}: ${runs}${check.reason ? ` · ${check.reason}` : ""}`
}

/** A chart of this dashboard opens here, whatever host the observation recorded. */
function chartHref(url: string): string {
  try {
    const parsed = new URL(url)
    return parsed.host === "ij-perf.labs.jb.gg" || parsed.host === globalThis.location.host ? parsed.pathname + parsed.search : url
  } catch {
    return url
  }
}
</script>
