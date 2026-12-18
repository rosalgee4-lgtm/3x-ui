import { useTranslation } from 'react-i18next';
import { Input } from 'antd';

import { FormField, rhfZodValidate } from '@/components/form/rhf';
import { AnytlsInboundSettingsSchema } from '@/schemas/protocols/inbound/anytls';

export default function AnytlsFields() {
  const { t } = useTranslation();
  return (
    <FormField
      name={['settings', 'paddingScheme']}
      label={t('pages.xray.anytls.paddingScheme')}
      tooltip={t('pages.xray.anytls.paddingSchemeHint')}
      rules={{ validate: rhfZodValidate(AnytlsInboundSettingsSchema.shape.paddingScheme) }}
    >
      <Input.TextArea
        autoSize={{ minRows: 3, maxRows: 12 }}
        spellCheck={false}
        placeholder={'stop=8\n0=30-30\n1=100-400'}
      />
    </FormField>
  );
}
