import { useTranslation } from 'react-i18next';

import { NativeSelect } from '@/components/form/NativeSelect';
import { FormField } from '@/components/form/rhf';

export default function JuicityFields() {
  const { t } = useTranslation();
  return (
    <FormField
      name={['settings', 'congestionControl']}
      label={t('pages.xray.juicity.congestionControl')}
      tooltip={t('pages.xray.juicity.congestionControlHint')}
    >
      <NativeSelect
        options={[
          { label: 'BBR', value: 'bbr' },
          { label: 'CUBIC', value: 'cubic' },
          { label: 'New Reno', value: 'new_reno' },
        ]}
      />
    </FormField>
  );
}
