-- Argo CD health check for altinnator.kartverket.no/MaskinportenSchemaResource.
-- Drift that Altinnator overwrote is Healthy with a message, because Altinn already matches the spec again.
local hs = { status = "Progressing", message = "Waiting for Altinnator" }

local ready, drift
if obj.status ~= nil and obj.status.conditions ~= nil then
  for _, condition in ipairs(obj.status.conditions) do
    if condition.type == "Ready" then
      ready = condition
    elseif condition.type == "DriftCorrected" then
      drift = condition
    end
  end
end

if ready == nil or ready.observedGeneration ~= obj.metadata.generation then
  return hs
end

if ready.status ~= "True" then
  hs.status = "Degraded"
  hs.message = ready.message
elseif drift ~= nil and drift.status == "True" then
  hs.status = "Healthy"
  hs.message = drift.message
else
  hs.status = "Healthy"
  hs.message = ready.message
end
return hs
