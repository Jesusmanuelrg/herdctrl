# Sourced by app/build.sh and scripts/package.sh. It makes $flags, with the site that the downloads belong to.
# HERDCTRL_SITE    its address, such as https://herdctrl.com
# HERDCTRL_SIGNER  the public half of its SIGNING_KEY, as base64. Without both, herdctrl knows no site.
# HERDCTRL_UPDATES  the public half of the key that signs its new versions, as base64. Without it, herdctrl stays as it is.
flags="-s -w"
if [ -n "${HERDCTRL_SITE:-}${HERDCTRL_SIGNER:-}" ]; then
  [[ ${HERDCTRL_SITE:-} =~ ^https://[a-z0-9.-]+$ && ${HERDCTRL_SIGNER:-} =~ ^[A-Za-z0-9+/]{43}=$ ]] ||
    { echo "HERDCTRL_SITE and HERDCTRL_SIGNER go together: an address with https:// and a key as base64" >&2; exit 1; }
  flags+=" -X main.cloudAddress=$HERDCTRL_SITE -X main.cloudSigner=$HERDCTRL_SIGNER"
  if [ -n "${HERDCTRL_UPDATES:-}" ]; then
    [[ $HERDCTRL_UPDATES =~ ^[A-Za-z0-9+/]{43}=$ ]] || { echo "HERDCTRL_UPDATES is a key as base64" >&2; exit 1; }
    flags+=" -X main.updateKey=$HERDCTRL_UPDATES"
  fi
fi
