import { useState } from 'react'
import { useConfig } from '../../lib/config'
import OtpSignIn from './OtpSignIn'
import PasswordSignIn from './PasswordSignIn'

type Mode = 'signin' | 'register' | 'otp'

/**
 * Customer sign-in. GET /config says which methods the API offers (until it answers, or if it
 * cannot be read, only the password form is offered, so the form never waits on it): the password form is
 * the default, "Create an account" is one tap away, and the SMS-code form is offered only
 * when the API can send codes (it is never shown otherwise).
 */
export default function SignIn() {
  const { config } = useConfig()
  const [chosen, setChosen] = useState<Mode | null>(null)
  // The API said SMS codes are off although /config said otherwise: stop offering them.
  const [otpRefused, setOtpRefused] = useState(false)
  const [flash, setFlash] = useState<string | null>(null)

  const otpAvailable = config.auth.otp && !otpRefused
  // Without password sign-in (not expected) the code form is all there is.
  const fallback: Mode = config.auth.password || !otpAvailable ? 'signin' : 'otp'
  let mode: Mode = chosen ?? fallback
  if (mode === 'otp' && !otpAvailable) mode = 'signin'

  const switchTo = (to: Mode) => {
    setFlash(null)
    setChosen(to)
  }

  if (mode === 'otp') {
    return (
      <OtpSignIn
        onUsePassword={() => switchTo('signin')}
        onUnavailable={(message) => {
          setOtpRefused(true)
          setFlash(message)
          setChosen('signin')
        }}
      />
    )
  }
  return <PasswordSignIn key={mode} register={mode === 'register'} otpAvailable={otpAvailable} notice={flash} onSwitch={switchTo} />
}
