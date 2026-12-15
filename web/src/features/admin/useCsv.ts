import { useState } from 'react'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { adminError, useTranslation } from './i18n'
import { withQuery, type Params } from './usePaged'

/** Downloads a list as CSV. `truncated` says the last file left rows out (the X-Truncated header). */
export function useCsv() {
  const { t } = useTranslation()
  const toast = useToast()
  const [busy, setBusy] = useState(false)
  const [truncated, setTruncated] = useState(false)
  async function download(path: string, name: string, params: Params = {}) {
    setBusy(true)
    setTruncated(false)
    let cut = false
    try {
      const blob = await api.blob(withQuery(path, { ...params, format: 'csv' }), { onResponse: (res) => (cut = res.headers.get('X-Truncated') === 'true') })
      saveBlob(blob, name)
      setTruncated(cut)
    } catch (e) {
      toast.show({ message: adminError(t, e), tone: 'error' })
    } finally {
      setBusy(false)
    }
  }
  return { busy, truncated, download }
}
