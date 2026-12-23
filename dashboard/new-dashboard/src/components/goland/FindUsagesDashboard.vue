<template>
  <DashboardPage
    :with-installer="false"
    db-name="perfintDev"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    persistent-id="goland_findusages_dashboard"
    table="goland"
  >
    <template
      v-for="group in allGroups"
      :key="group.value"
    >
      <Divider :label="group.title" />
      <section>
        <GroupProjectsChart
          v-for="chart in group.charts"
          :key="chart.key"
          :label="`${group.prefix}: ${chart.label}`"
          :measure="chart.measure"
          :projects="group.projects"
        />
      </section>
      <JvmCostAccordion
        :title="group.title"
        :prefix="group.prefix"
        :projects="group.projects"
        :charts="group.jvmCharts"
      />
    </template>

    <AdditionalMetrics :projects="allProjects" />
  </DashboardPage>
</template>

<script lang="ts" setup>
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"
import Divider from "../common/Divider.vue"
import AdditionalMetrics from "./AdditionalMetrics.vue"
import JvmCostAccordion from "./JvmCostAccordion.vue"
import { jvmCostCharts } from "./jvmCostCharts"

interface ChartDef {
  key: string
  label: string
  measure: string
}

interface GroupDef {
  value: string
  title: string
  prefix: string
  projects: string[]
  charts: ChartDef[]
  jvmCharts: ChartDef[]
}

const findUsagesProjects = [
  "vault/backend(interface)",
  "vault/list(method)",
  "vault/path(struct)",
  "vault/string(method)",
  "vault/unmarshalJSON(method)",
  "pocketbase/write(method)",
  "pocketbase/start(method)",
  "pocketbase/open(method)",
  "pocketbase/file(struct)",
  "pocketbase/close(method)",
]
const allProjects = findUsagesProjects

const findUsagesCharts: ChartDef[] = [
  { key: "total", label: "Total Execution Time", measure: "findUsages" },
  { key: "firstUsage", label: "First Usage Time", measure: "findUsages_firstUsage" },
  { key: "popup", label: "Popup Shown", measure: "findUsage_popup" },
  { key: "number", label: "Number of Usages", measure: "findUsages#number" },
]

const allGroups: GroupDef[] = [
  {
    value: "findUsages",
    title: "Find Usages",
    prefix: "Find Usages",
    projects: findUsagesProjects,
    charts: findUsagesCharts,
    jvmCharts: jvmCostCharts("findUsages", "Find Usages", "findUsages"),
  },
]
</script>
