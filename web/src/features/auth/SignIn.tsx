import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { LoadingBlock } from '../../components/Skeleton'
import { useConfig } from '../../lib/config'
import { AuthLayout } from './AuthLayout'
import OtpSignIn from './OtpSignIn'
import PasswordSignIn from './PasswordSignIn'
import { useSignInChrome } from './signInChrome'

type Mode = 'signin' | 'register' | 'otp'

/**
 * Customer sign-in. GET /config says which methods the API offers: the password form is
 * the default, "Create an account" is one tap away, and the SMS-code form is offered only
 * when the API can send codes (it is never shown otherwise).
 */
export default function SignIn() {
  const { t } = useTranslation()
  const { config, isSettled } = useConfig()
  const [chosen, setChosen] = useState<Mode | null>(null)
  // The API said SMS codes are off although /config said otherwise: stop offering them.
  const [otpRefused, setOtpRefused] = useState(false)
  const [flash, setFlash] = useState<string | null>(null)
  const chrome = useSignInChrome()

  if (!isSettled) {
    return (
      <AuthLayout title={t('auth.signInTitle')} notice={chrome.notice} footer={chrome.footer}>
        <LoadingBlock lines={4} />
      </AuthLayout>
    )
  }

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
