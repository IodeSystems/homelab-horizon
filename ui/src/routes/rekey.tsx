import { useCallback, useEffect, useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import QRCode from "qrcode";
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  CircularProgress,
  FormControlLabel,
  Radio,
  RadioGroup,
  TextField,
  Typography,
} from "@mui/material";
import { apiFetch } from "../api/client";
import type { SelfRekeyResp, SelfRekeyStatusResp } from "../api/generated-types";
import { fillConfig, generateWGKeyPair, x25519Unavailable } from "../components/invite/keygen";
import { ConfigHandoff, pageCardSx, pageContentSx, pageFrameSx, pageTitleSx } from "../components/invite/ConfigHandoff";

// A VPN client re-keys itself, in place (internal/server/rekey_self.go).
//
// Opened ON the device, THROUGH its tunnel: hz knows the device by the
// address it comes from. The new key is made on the device — in the WireGuard
// app, with `wg genkey`, or here in the browser — and hz gets the public half
// only. It takes the device's place on its first connection; until then the
// old key keeps working. The owner's authenticator code is required, because
// whoever stole the old key holds this tunnel too.
//
// Laid out for a phone first: that is where the WireGuard app's key editor is.

export type KeySource = "app" | "browser";

export type RekeyState =
  | { kind: "loading" }
  | { kind: "offvpn" }
  | { kind: "ready"; status: SelfRekeyStatusResp; error?: string }
  | { kind: "working"; status: SelfRekeyStatusResp }
  | { kind: "staged"; status: SelfRekeyStatusResp; staged: SelfRekeyResp; config?: string; qrSvg?: string }
  | { kind: "done"; name: string; publicKey: string };

const short = (k: string) => (k.length > 8 ? `${k.slice(0, 8)}…` : k);
const until = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });

function Steps({ items }: { items: React.ReactNode[] }) {
  return (
    <Box component="ol" sx={{ pl: 2.5, my: 1, "& li": { mb: 0.75 } }}>
      {items.map((it, i) => (
        <Typography component="li" variant="body2" key={i}>
          {it}
        </Typography>
      ))}
    </Box>
  );
}

export function RekeyView({
  state,
  source,
  onSource,
  publicKey,
  onPublicKey,
  username,
  onUsername,
  code,
  onCode,
  onStage,
}: {
  state: RekeyState;
  source: KeySource;
  onSource: (s: KeySource) => void;
  publicKey: string;
  onPublicKey: (s: string) => void;
  username: string;
  onUsername: (s: string) => void;
  code: string;
  onCode: (s: string) => void;
  onStage: () => void;
}) {
  const body = (() => {
    switch (state.kind) {
      case "loading":
        return <CircularProgress size={24} />;
      case "offvpn":
        return (
          <Alert severity="info">
            Open this page on the device you want to re-key, while it is connected to the VPN: hz knows the device by
            the tunnel it comes through.
          </Alert>
        );
      case "done":
        return (
          <Alert severity="success" data-rekey-done>
            Done. <strong>{state.name}</strong> now uses key {short(state.publicKey)}, and the old key no longer
            connects. If you imported the new config as a second tunnel, delete the old one.
          </Alert>
        );
      case "staged":
        return (
          <>
            <Typography variant="body2" sx={{ mb: 2 }}>
              <strong>{state.staged.name}</strong> · new key {short(state.staged.pending.publicKey)} is staged until{" "}
              {until(state.staged.pending.expiresAt)}.
            </Typography>
            {state.config ? (
              <>
                <ConfigHandoff name={state.staged.name} config={state.config} qrSvg={state.qrSvg} />
                <Typography variant="body2" sx={{ mt: 2 }}>
                  Switch from the old tunnel to the new one, and connect.
                </Typography>
              </>
            ) : (
              <Steps
                items={[
                  <>Back in the WireGuard app, <strong>save</strong> the tunnel (with the new private key).</>,
                  <>Turn the tunnel off and on.</>,
                ]}
              />
            )}
            <Alert severity="info" icon={<CircularProgress size={18} />} sx={{ mt: 2 }}>
              Waiting for the new key's first connection. Then hz moves this device to it and the old key stops working.
              This page may lose its connection for a moment while you switch.
            </Alert>
          </>
        );
      case "ready":
      case "working": {
        const st = state.status;
        const busy = state.kind === "working";
        const keyOK = source === "browser" || /^[A-Za-z0-9+/]{43}=$/.test(publicKey.trim());
        return (
          <>
            {state.kind === "ready" && state.error ? (
              <Alert severity="error" sx={{ mb: 2 }}>
                {state.error}
              </Alert>
            ) : null}
            <Box sx={{ mb: 2 }}>
              <Typography sx={{ fontWeight: 600 }}>{st.name}</Typography>
              <Typography variant="body2" color="text.secondary">
                {st.address} · key {short(st.publicKey ?? "")}
              </Typography>
            </Box>
            {st.pending ? (
              <Alert severity="info" sx={{ mb: 2 }}>
                Key {short(st.pending.publicKey)} is already staged until {until(st.pending.expiresAt)}. Staging another
                replaces it.
              </Alert>
            ) : null}
            <Typography variant="body2" color="text.secondary" sx={{ mb: 1 }}>
              The new key is made on this device; hz gets only its public half. It takes over on its first connection,
              keeping the name, address and access. The current key works until then.
            </Typography>
            <RadioGroup value={source} onChange={(e) => onSource(e.target.value as KeySource)} sx={{ mb: 1 }}>
              <FormControlLabel value="app" control={<Radio size="small" />} label={<Typography variant="body2">Make the key in the WireGuard app</Typography>} />
              <FormControlLabel value="browser" control={<Radio size="small" />} label={<Typography variant="body2">Make it here and download a new config</Typography>} />
            </RadioGroup>
            {source === "app" ? (
              <>
                <Steps
                  items={[
                    <>In WireGuard, edit this tunnel and tap the <strong>generate</strong> button beside Private key. Don&apos;t save yet.</>,
                    <>Copy the <strong>Public key</strong> it shows, and paste it here.</>,
                  ]}
                />
                <TextField
                  fullWidth
                  size="small"
                  label="New public key"
                  value={publicKey}
                  onChange={(e) => onPublicKey(e.target.value)}
                  error={publicKey !== "" && !keyOK}
                  helperText={publicKey !== "" && !keyOK ? "A WireGuard public key is 44 characters of base64" : "On a computer: wg genkey | tee new.key | wg pubkey"}
                  slotProps={{ htmlInput: { spellCheck: false, autoCapitalize: "off", autoCorrect: "off" } }}
                  sx={{ mb: 2 }}
                />
              </>
            ) : null}
            <TextField
              fullWidth
              size="small"
              label={st.owner ? `Username (this device is ${st.owner}'s)` : "Username"}
              value={username}
              onChange={(e) => onUsername(e.target.value)}
              autoComplete="username"
              slotProps={{ htmlInput: { autoCapitalize: "off" } }}
              sx={{ mb: 2 }}
            />
            <TextField
              fullWidth
              size="small"
              label="Code from your authenticator app"
              value={code}
              onChange={(e) => onCode(e.target.value)}
              autoComplete="one-time-code"
              slotProps={{ htmlInput: { inputMode: "numeric" } }}
              sx={{ mb: 2 }}
            />
            <Button variant="contained" size="large" fullWidth onClick={onStage} disabled={busy || !keyOK || !username.trim() || !code.trim()}>
              {busy ? "Staging…" : "Stage new key"}
            </Button>
          </>
        );
      }
    }
  })();
  return (
    <Box sx={pageFrameSx}>
      <Card sx={pageCardSx}>
        <CardContent sx={pageContentSx}>
          <Typography variant="h5" gutterBottom sx={pageTitleSx}>
            Re-key this VPN device
          </Typography>
          {body}
        </CardContent>
      </Card>
    </Box>
  );
}

function RekeyPage() {
  const [state, setState] = useState<RekeyState>({ kind: "loading" });
  const [source, setSource] = useState<KeySource>("app");
  const [publicKey, setPublicKey] = useState("");
  const [username, setUsername] = useState("");
  const [code, setCode] = useState("");

  const load = useCallback(async () => {
    const status = await apiFetch<SelfRekeyStatusResp>("/vpn/self/rekey");
    return status;
  }, []);

  useEffect(() => {
    let live = true;
    load()
      .then((status) => {
        if (!live) return;
        if (!status.name) return setState({ kind: "offvpn" });
        if (status.owner) setUsername(status.owner);
        setState({ kind: "ready", status });
      })
      .catch(() => live && setState({ kind: "offvpn" }));
    return () => {
      live = false;
    };
  }, [load]);

  // While staged, watch for the swap. Errors are expected: the tunnel drops
  // while the device switches keys.
  useEffect(() => {
    if (state.kind !== "staged") return;
    const want = state.staged.pending.publicKey;
    const name = state.staged.name;
    const t = setInterval(() => {
      load()
        .then((s) => {
          if (s.publicKey === want) setState({ kind: "done", name, publicKey: want });
        })
        .catch(() => {});
    }, 3000);
    return () => clearInterval(t);
  }, [state, load]);

  const stage = async () => {
    if (state.kind !== "ready") return;
    const status = state.status;
    setState({ kind: "working", status });
    try {
      let pair: { privateKey: string; publicKey: string } | undefined;
      if (source === "browser") {
        const why = await x25519Unavailable();
        if (why) throw new Error(why);
        pair = await generateWGKeyPair();
      }
      const staged = await apiFetch<SelfRekeyResp>("/vpn/self/rekey", {
        method: "POST",
        body: JSON.stringify({ publicKey: pair ? pair.publicKey : publicKey.trim(), username: username.trim(), code: code.trim() }),
      });
      setCode("");
      if (pair) {
        const config = fillConfig(staged.config, pair.privateKey);
        const qrSvg = await QRCode.toString(config, { type: "svg", margin: 1, width: 240 }).catch(() => "");
        setState({ kind: "staged", status, staged, config, qrSvg });
      } else {
        setState({ kind: "staged", status, staged });
      }
    } catch (e) {
      setCode("");
      setState({ kind: "ready", status, error: (e as Error).message });
    }
  };

  return (
    <RekeyView
      state={state}
      source={source}
      onSource={setSource}
      publicKey={publicKey}
      onPublicKey={setPublicKey}
      username={username}
      onUsername={setUsername}
      code={code}
      onCode={setCode}
      onStage={stage}
    />
  );
}

export const Route = createFileRoute("/rekey")({
  component: RekeyPage,
});
