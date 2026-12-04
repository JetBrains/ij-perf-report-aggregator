<template>
  <DashboardPage
    db-name="perfUnitTests"
    table="report"
    persistent-id="ideCliHooks"
    :initial-machine="initialMachine"
    :initial-mode="[defaultModeName]"
    :with-installer="false"
  >
    <template
      v-for="agent in HOOK_AGENTS"
      :key="agent.id"
    >
      <Divider :label="agent.label" />
      <section>
        <GroupProjectsChart
          v-for="chart in charts"
          :key="chart.measure"
          :label="`${agent.label} ${chart.label}`"
          :measure="chart.measure"
          :projects="agent.projects"
          :aliases="HOOK_CASES"
          :value-unit="chart.valueUnit"
        />
      </section>
    </template>
  </DashboardPage>
</template>

<script setup lang="ts">
import { defaultModeName } from "../../configurators/TestModeConfigurator"
import DashboardPage from "../common/DashboardPage.vue"
import Divider from "../common/Divider.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import { HOOK_AGENTS, HOOK_CASES, MEDIAN, MEDIAN_US, P95, P95_US } from "./ideCliProjects"

defineProps<{ initialMachine: string }>()

const charts = [
  { label: "median (ms)", measure: MEDIAN, valueUnit: "ms" },
  { label: "p95 (ms)", measure: P95, valueUnit: "ms" },
  { label: "median (µs)", measure: MEDIAN_US, valueUnit: "counter" },
  { label: "p95 (µs)", measure: P95_US, valueUnit: "counter" },
] as const
</script>
