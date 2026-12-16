<template>
  <section class="flex flex-col gap-2">
    <h2 class="font-semibold">Signals</h2>
    <div
      v-for="link in incident.links"
      :key="link.linkId"
      class="flex flex-col gap-1.5 rounded border border-gray-200 dark:border-gray-700 p-3 text-sm"
    >
      <div class="flex items-center justify-between gap-2">
        <span class="flex items-center gap-2">
          <span class="rounded bg-gray-100 dark:bg-gray-800 px-1.5 py-0.5 text-xs font-medium">{{ link.role.toLowerCase() }}</span>
          <template v-if="link.observation">
            <span class="font-medium">{{ link.observation.point.series.project }} · {{ link.observation.point.series.metric }}</span>
            <span>{{ link.observation.point.series.machine }} · {{ link.observation.point.series.branch }}</span>
          </template>
          <span v-else>{{ link.signal.type }}</span>
        </span>
        <span class="flex items-center gap-2">
          <span v-if="link.health">{{ HEALTH_LABELS[link.health] }}</span>
          <Button
            v-if="link.role !== 'PRIMARY' && incident.summary.status !== 'RESOLVED'"
            v-tooltip.left="'Detach this signal'"
            icon="pi pi-times"
            size="small"
            text
            severity="secondary"
            @click="emit('detach', link.linkId)"
          />
        </span>
      </div>
      <template v-if="link.observation">
        <span>
          <template v-if="link.observation.previousRun">
            <a
              :href="link.observation.previousRun.url"
              target="_blank"
              class="underline"
              >{{ link.observation.previousRun.buildNumber || link.observation.previousRun.buildId }}</a
            >
            →
          </template>
          <a
            :href="link.observation.point.run.url"
            target="_blank"
            class="underline"
            >{{ link.observation.point.run.buildNumber || link.observation.point.run.buildId }}</a
          >
          · {{ link.observation.point.run.observedAt.slice(0, 10) }} · {{ link.observation.source.toLowerCase() }}
        </span>
        <span>
          <template v-if="link.observation.before"
            >{{ formatValue(link.observation.before.value, link.observation.point.series.unit) }} (n={{ link.observation.before.n }}) →
          </template>
          {{ formatValue(link.observation.after.value, link.observation.point.series.unit) }} (n={{ link.observation.after.n }})
          <span class="font-medium">{{ formatDelta(link.observation.before?.value, link.observation.after.value, link.observation.point.series.unit) }}</span>
          · {{ link.observation.point.series.statistic }}, {{ link.observation.point.series.better.toLowerCase() }} is better
        </span>
        <a
          :href="chartHref(link.observation.chartUrl)"
          class="text-primary dark:text-primary-dark underline"
          >Open the chart</a
        >
      </template>
      <div
        v-if="checkOf(link.linkId)"
        class="flex flex-col gap-0.5 border-t border-gray-200 dark:border-gray-700 pt-1.5"
      >
        <span>
          Recovery check: <span class="font-medium">{{ checkOf(link.linkId)?.state.toLowerCase() }}</span>, {{ checkOf(link.linkId)?.eligible }} of
          {{ checkOf(link.linkId)?.required }} runs within
          {{ checkOf(link.linkId)?.limit == undefined ? "the corridor" : formatValue(checkOf(link.linkId)!.limit!, link.observation?.point.series.unit ?? "") }}
        </span>
        <span v-if="checkOf(link.linkId)?.reason">{{ checkOf(link.linkId)?.reason }}</span>
        <span v-if="checkOf(link.linkId)?.firstRecovered">
          First recovered run:
          <a
            :href="checkOf(link.linkId)?.firstRecovered?.url"
            target="_blank"
            class="underline"
            >{{ checkOf(link.linkId)?.firstRecovered?.buildId }}</a
          >
          on {{ checkOf(link.linkId)?.firstRecovered?.observedAt.slice(0, 10) }}
        </span>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { formatDelta, formatValue, HEALTH_LABELS, Incident } from "./incidentsApi"

const { incident } = defineProps<{ incident: Incident }>()
const emit = defineEmits<{ detach: [linkId: string] }>()

function checkOf(linkId: string) {
  return incident.checks?.find((check) => check.linkId === linkId)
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
