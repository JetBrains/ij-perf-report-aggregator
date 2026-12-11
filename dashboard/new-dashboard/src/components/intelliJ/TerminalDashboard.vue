<template>
  <DashboardPage
    db-name="perfintDev"
    table="idea"
    persistent-id="idea_terminal_dashboard"
    initial-machine="Linux EC2 C6id.8xlarge (32 vCPU Xeon, 64 GB)"
    :with-installer="false"
  >
    <ChartAccordion
      :multiple="true"
      :value="sections.map((section) => section.title)"
    >
      <AccordionPanel
        v-for="section in sections"
        :key="section.title"
        :value="section.title"
      >
        <AccordionHeader>{{ section.title }}</AccordionHeader>
        <AccordionContent>
          <GroupProjectsChart
            v-for="chart in section.charts"
            :key="chart.label"
            :label="chart.label"
            :measure="chart.measure"
            :projects="chart.projects"
            :description="chart.description"
            :legend-formatter="legendFormatter"
          />
        </AccordionContent>
      </AccordionPanel>
    </ChartAccordion>
  </DashboardPage>
</template>

<script setup lang="ts">
import AccordionContent from "openvue/accordioncontent"
import AccordionHeader from "openvue/accordionheader"
import AccordionPanel from "openvue/accordionpanel"
import ChartAccordion from "../charts/ChartAccordion.vue"
import GroupProjectsChart from "../charts/GroupProjectsChart.vue"
import DashboardPage from "../common/DashboardPage.vue"

// The tests: plugins/terminal/openspec/specs/performance-tests/spec.md in the ultimate repository.
// A project is `<test>/<case>/<shell>`, and a metric is `<test metric>#<attribute>`.
// A chart holds only series of a similar size, so that a step stays visible: the cases of a test differ up to 15 times.

// A legend shows the attribute of a chart with several metrics, "terminal-startup/bash – terminal_startup#first_output" -> "first_output",
// and a project without its test, "terminal-typing/empty-prompt" -> "empty-prompt". The tooltip keeps the full name.
function legendFormatter(name: string): string {
  const hashIndex = name.lastIndexOf("#")
  return hashIndex === -1 ? name.replace(/^terminal-[a-z]+\//, "") : name.slice(hashIndex + 1)
}

interface TerminalChart {
  // The anchor of a chart comes from its label, so a label must be unique on the page.
  label: string
  measure: string | string[]
  projects: string[]
  description?: string
}

interface Section {
  title: string
  charts: TerminalChart[]
}

function cpuTimeChart(labelPrefix: string, metric: string, projects: string[]): TerminalChart {
  return { label: `${labelPrefix}: CPU time`, measure: `${metric}#jvm.cpu.time.ms`, projects, description: "CPU time of the IDE process, native code included." }
}

function heapAllocationChart(labelPrefix: string, metric: string, projects: string[]): TerminalChart {
  return {
    label: `${labelPrefix}: Heap allocation`,
    measure: `${metric}#jvm.alloc.mb`,
    projects,
    description: "Java heap allocation only: the native memory of the emulator is not in it.",
  }
}

// The startup runs in bash on Linux and in PowerShell on Windows; the machine selector shows one of them.
function startupProjects(...testCases: string[]): string[] {
  return testCases.flatMap((testCase) => ["bash", "powershell"].map((shell) => `terminal-startup/${testCase}/${shell}`))
}

// PowerShell has no shell integration on the Windows agents, so it has no prompt_ready.
const startupEvents = ["cursor_painted", "process_started", "first_output", "prompt_ready"].map((event) => `terminal_startup#${event}`)
const startupCostProjects = startupProjects("first-tab", "new-tab")

const typingProjects = ["empty-prompt", "after-output"].map((testCase) => `terminal-typing/${testCase}/bash`)
const typingLatency = ["mean_value", "p50", "p90", "max"].map((statistic) => `terminal_typing#latency#${statistic}`)

const replayProjects = ["terminal-replay/claude-code-fullscreen/bash"]

// scroll takes about 4 times longer than the other cases, so it has charts of its own.
const throughputProjects = ["ascii", "unicode", "csi", "long-lines"].map((testCase) => `terminal-throughput/${testCase}/bash`)
const scrollProjects = ["terminal-throughput/scroll/bash"]

function runTimeChart(label: string, projects: string[]): TerminalChart {
  return { label, measure: "terminal_throughput#run_time", projects, description: "Mean time of the 3 runs that print the 150 MiB file." }
}

const sections: Section[] = [
  {
    title: "Startup",
    charts: [
      {
        label: "Restored tab: Time from the IDE start",
        measure: startupEvents,
        projects: startupProjects("restored-tab"),
        description: "Start of the IDE that reopens the Terminal Tool Window on startup. Time starts from the bootstrap span.",
      },
      {
        label: "First tab: Time from the click",
        measure: startupEvents,
        projects: startupProjects("first-tab"),
        description: "The time from the tool window stripe click for the first terminal tab in IDE session.",
      },
      {
        label: "New tab: Time from the click",
        measure: startupEvents,
        projects: startupProjects("new-tab"),
        description: "The time from the 'New Tab' button click in already opened Terminal Tool Window.",
      },
      cpuTimeChart("Startup", "terminal_startup", startupCostProjects),
      heapAllocationChart("Startup", "terminal_startup", startupCostProjects),
    ],
  },
  {
    title: "Typing",
    charts: [
      {
        label: "Empty prompt: Latency",
        measure: typingLatency,
        projects: ["terminal-typing/empty-prompt/bash"],
        description: "Typing 200 characters with various delay between typings.",
      },
      {
        label: "After output: Latency",
        measure: typingLatency,
        projects: ["terminal-typing/after-output/bash"],
        description: "Typing 200 characters with various delay between typings, but after the terminal printed the 150 MiB CSI file.",
      },
      cpuTimeChart("Typing", "terminal_typing", typingProjects),
      heapAllocationChart("Typing", "terminal_typing", typingProjects),
    ],
  },
  {
    title: "Replay",
    charts: [
      {
        label: "Claude Code fullscreen: Overrun",
        measure: "terminal_replay#overrun",
        projects: replayProjects,
        description: "Time of the Claude Code session replay over the length of the recording. It includes the start of asciinema and the echo of the command.",
      },
      cpuTimeChart("Claude Code fullscreen", "terminal_replay", replayProjects),
      heapAllocationChart("Claude Code fullscreen", "terminal_replay", replayProjects),
    ],
  },
  {
    title: "Throughput",
    charts: [
      runTimeChart("Throughput: Run time", throughputProjects),
      runTimeChart("Throughput scroll: Run time", scrollProjects),
      cpuTimeChart("Throughput", "terminal_throughput", throughputProjects),
      cpuTimeChart("Throughput scroll", "terminal_throughput", scrollProjects),
      heapAllocationChart("Throughput", "terminal_throughput", throughputProjects),
      heapAllocationChart("Throughput scroll", "terminal_throughput", scrollProjects),
    ],
  },
]
</script>
