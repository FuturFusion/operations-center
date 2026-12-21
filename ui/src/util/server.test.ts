// @vitest-environment node
import { expect, test } from "vitest";
import {
  primaryApplicationLabel,
  primaryApplicationOptions,
  primaryApplicationVersion,
} from "util/server";
import { ApplicationVersionData, Server } from "types/server";

const server = (applications: ApplicationVersionData[] | null) =>
  ({ version_data: { applications } }) as Server;

test.each([
  { name: "no applications", applications: null, want: "" },
  {
    name: "secondary application only",
    applications: [{ name: "incus-ceph", version: "1" }],
    want: "",
  },
  {
    name: "primary after secondary",
    applications: [
      { name: "incus-ceph", version: "1" },
      { name: "incus", version: "6.0" },
    ],
    want: "6.0",
  },
  {
    name: "friendly version preferred",
    applications: [
      { name: "incus", version: "202611180000", friendly_version: "6.18" },
    ],
    want: "6.18",
  },
])("primaryApplicationVersion with $name", ({ applications, want }) => {
  expect(primaryApplicationVersion(server(applications))).toBe(want);
});

test.each([
  {
    name: "no deployable applications",
    deployable: [],
    current: "",
    want: [""],
  },
  {
    name: "current value is deployable",
    deployable: ["incus-lts-7.0", "migration-manager"],
    current: "incus-lts-7.0",
    want: ["", "incus-lts-7.0", "migration-manager"],
  },
  {
    name: "current value is not deployable",
    deployable: ["incus-lts-7.0", "migration-manager"],
    current: "incus",
    want: ["", "incus-lts-7.0", "migration-manager", "incus"],
  },
])("primaryApplicationOptions with $name", ({ deployable, current, want }) => {
  expect(primaryApplicationOptions(deployable, current)).toEqual(want);
});

test.each([
  {
    name: "empty option",
    deployable: ["incus-lts-7.0"],
    option: "",
    want: "Select an application",
  },
  {
    name: "deployable option",
    deployable: ["incus-lts-7.0"],
    option: "incus-lts-7.0",
    want: "Incus (7.0 LTS)",
  },
  {
    name: "option, that is not deployable",
    deployable: ["incus-lts-7.0"],
    option: "incus",
    want: "Incus (not deployable)",
  },
  {
    name: "unknown option, that is not deployable",
    deployable: ["incus-lts-7.0"],
    option: "other",
    want: "other (not deployable)",
  },
])("primaryApplicationLabel with $name", ({ deployable, option, want }) => {
  expect(primaryApplicationLabel(deployable, option)).toEqual(want);
});
