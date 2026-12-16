import { useAuth, type SessionReply } from '../app/auth.store'
import { api } from './api'

/** Passkeys (WebAuthn): the browser's binary values travel as base64url. */

export const passkeysSupported = () => typeof window !== 'undefined' && typeof window.PublicKeyCredential === 'function' && !!navigator.credentials

const toBytes = (v: string): Uint8Array<ArrayBuffer> => Uint8Array.from(atob(v.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0))
const toText = (b: ArrayBuffer): string => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')

interface Descriptor {
  type: 'public-key'
  id: string
  transports?: AuthenticatorTransport[]
}
type CreationJson = Omit<PublicKeyCredentialCreationOptions, 'challenge' | 'user' | 'excludeCredentials'> & { challenge: string; user: { id: string; name: string; displayName: string }; excludeCredentials?: Descriptor[] }
type RequestJson = Omit<PublicKeyCredentialRequestOptions, 'challenge' | 'allowCredentials'> & { challenge: string; allowCredentials?: Descriptor[] }

const descriptors = (list?: Descriptor[]) => list?.map((d) => ({ ...d, id: toBytes(d.id) }))

export interface PasskeyInfo {
  id: string
  name: string
  created_at: string
  last_used_at: string | null
}

/** The person closed the device's prompt, or it timed out: nothing to report. */
export const isCancelled = (err: unknown) => err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError')

/** Signs in with whichever passkey the device offers; stores the session. */
export async function passkeyLogin(): Promise<SessionReply> {
  const { session_id, options } = await api.post<{ session_id: string; options: RequestJson }>('/auth/passkey/login/options', {})
  const cred = (await navigator.credentials.get({ publicKey: { ...options, challenge: toBytes(options.challenge), allowCredentials: descriptors(options.allowCredentials) } })) as PublicKeyCredential
  const r = cred.response as AuthenticatorAssertionResponse
  const s = await api.post<SessionReply>('/auth/passkey/login', {
    session_id,
    credential: {
      id: cred.id,
      rawId: toText(cred.rawId),
      type: cred.type,
      response: { clientDataJSON: toText(r.clientDataJSON), authenticatorData: toText(r.authenticatorData), signature: toText(r.signature), userHandle: r.userHandle ? toText(r.userHandle) : undefined },
    },
  })
  useAuth.getState().setSession(s)
  return s
}

/** Adds a passkey for this device to the signed-in account. */
export async function addPasskey(password: string, name: string): Promise<PasskeyInfo> {
  const { session_id, options } = await api.post<{ session_id: string; options: CreationJson }>('/auth/passkeys/options', password ? { password } : {})
  const cred = (await navigator.credentials.create({
    publicKey: { ...options, challenge: toBytes(options.challenge), user: { ...options.user, id: toBytes(options.user.id) }, excludeCredentials: descriptors(options.excludeCredentials) },
  })) as PublicKeyCredential
  const r = cred.response as AuthenticatorAttestationResponse
  return api.post<PasskeyInfo>('/auth/passkeys', {
    session_id,
    name,
    credential: {
      id: cred.id,
      rawId: toText(cred.rawId),
      type: cred.type,
      response: { clientDataJSON: toText(r.clientDataJSON), attestationObject: toText(r.attestationObject), transports: r.getTransports?.() ?? [] },
    },
  })
}
