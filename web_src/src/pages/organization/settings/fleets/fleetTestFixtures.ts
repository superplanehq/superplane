export const fleet = {
  id: "self-hosted",
  enabled: true,
  runnerVersion: "v1",
  spec: {
    operatingSystem: "linux",
    architecture: "amd64",
    cpuMillicores: 1000,
    memoryMb: 1024,
    diskGb: 20,
    capabilities: ["docker"],
  },
};

export const payAsYouGoFleetBilling = {
  billingEnabled: true,
  catalogKey: "pay_as_you_go",
  occupiedSeats: 3,
  productFeatures: { own_machines: false },
  availablePlans: [
    {
      key: "team",
      name: "Team",
      perSeat: true,
      priceCents: "2000",
      checkoutAvailable: true,
      productFeatures: ["own_machines"],
    },
  ],
};

export function fleetCapacityResponse(failed: boolean) {
  if (failed) return Response.json({ code: 14 }, { status: 503 });
  return Response.json({ pendingRunners: "4", idleRunners: "1", busyRunners: "2", terminatedRunners: "5" });
}
