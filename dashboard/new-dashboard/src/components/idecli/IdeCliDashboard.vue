<template>
  <DashboardPage
    db-name="perfUnitTests"
    table="report"
    persistent-id="ideCliDashboard"
    :initial-machine="initialMachine"
    :initial-mode="[defaultModeName]"
    :with-installer="false"
  >
    <Divider label="Logback imports" />
    <section>
      <GroupProjectsChart
        v-for="item in IMPORTS"
        :key="item.project"
        :label="item.label"
        :measure="[MEDIAN, P95]"
        :projects="[item.project]"
        value-unit="ms"
      />
    </section>
    <Divider label="Commands on Logback" />
    <section>
      <GroupProjectsChart
        v-for="chart in javaCharts"
        :key="chart.label"
        :label="chart.label"
        :measure="chart.measure"
        :projects="chart.projects"
        :aliases="chart.aliases"
        value-unit="ms"
      />
    </section>
  </DashboardPage>
</template>

<script setup lang="ts">
import { defaultModeName } from "../../configurators/TestModeConfigurator"
import DashboardPage from "../common/DashboardPage.vue"
import Divider from "../common/Divider.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import { IMPORTS, JAVA_GROUPS, MEDIAN, P95 } from "./ideCliProjects"

defineProps<{ initialMachine: string }>()

const javaCharts = JAVA_GROUPS.flatMap((group) => [
  { ...group, label: `${group.label}: median`, measure: MEDIAN },
  { ...group, label: `${group.label}: p95`, measure: P95 },
])
</script>
