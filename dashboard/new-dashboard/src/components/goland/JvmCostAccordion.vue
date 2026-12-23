<template>
  <ChartAccordion :lazy="true">
    <AccordionPanel value="0">
      <AccordionHeader>{{ title }}: JVM cost</AccordionHeader>
      <AccordionContent>
        <section>
          <GroupProjectsChart
            v-for="chart in charts"
            :key="chart.key"
            :label="`${prefix}: ${chart.label}`"
            :measure="chart.measure"
            :projects="projects"
          />
        </section>
      </AccordionContent>
    </AccordionPanel>
  </ChartAccordion>
</template>

<script lang="ts" setup>
import AccordionContent from "openvue/accordioncontent"
import AccordionHeader from "openvue/accordionheader"
import AccordionPanel from "openvue/accordionpanel"
import ChartAccordion from "../charts/ChartAccordion.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"

defineProps<{ title: string; prefix: string; projects: string[]; charts: { key: string; label: string; measure: string }[] }>()
</script>
