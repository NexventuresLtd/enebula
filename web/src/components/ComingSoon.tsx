import { useTranslation } from 'react-i18next'
import { EmptyState } from './EmptyState'
import { PageHeader } from './PageHeader'

/**
 * Placeholder for a route whose page belongs to a later task (22–25). The
 * route table is complete; each later task replaces its element.
 */
export function ComingSoon({ titleKey, hintKey }: { titleKey: string; hintKey?: string }) {
  const { t } = useTranslation()
  return (
    <>
      <PageHeader title={t(titleKey)} />
      <EmptyState title={t('common.comingSoon')} description={t(hintKey ?? 'common.comingSoonHint')} />
    </>
  )
}
