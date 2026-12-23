local hs = { status = "Progressing", message = "Waiting for Altinnator" }
if obj.status == nil or obj.status.conditions == nil then
  return hs
end
local ready, drift
for _, c in ipairs(obj.status.conditions) do
  if c.type == "Ready" then ready = c end
  if c.type == "DriftCorrected" then drift = c end
end
if ready == nil or ready.observedGeneration ~= obj.metadata.generation then
  return hs
end
if ready.status ~= "True" then
  hs.status = "Degraded"
  hs.message = ready.reason .. ": " .. (ready.message or "")
  return hs
end
hs.status = "Healthy"
hs.message = ready.message or ""
if drift ~= nil and drift.status == "True" then
  hs.message = hs.message .. ". " .. (drift.message or "")
end
return hs
