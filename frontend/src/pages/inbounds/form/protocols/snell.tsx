import { useTranslation } from 'react-i18next';
import { Input, Switch } from 'antd';
import { useFormContext, useWatch } from 'react-hook-form';

import { NativeSelect } from '@/components/form/NativeSelect';
import { FormField } from '@/components/form/rhf';

export default function SnellFields() {
  const { t } = useTranslation();
  const { control } = useFormContext();
  const obfs = (useWatch({ control, name: 'settings.obfs' }) ?? '') as string;
  const version = useWatch({ control, name: 'settings.version' }) as number | undefined;
  return (
    <>
      <FormField
        name={['settings', 'version']}
        label={t('pages.xray.snell.version')}
        extra={version === 5 ? t('pages.xray.snell.versionHint') : undefined}
      >
        <NativeSelect
          options={[
            { label: 'v4', value: 4 },
            { label: 'v5', value: 5 },
          ]}
        />
      </FormField>

      <FormField
        name={['settings', 'obfs']}
        label={t('pages.xray.snell.obfs')}
        tooltip={t('pages.xray.snell.obfsHint')}
      >
        <NativeSelect
          options={[
            { label: t('none'), value: '' },
            { label: 'HTTP', value: 'http' },
            { label: 'TLS', value: 'tls' },
          ]}
        />
      </FormField>

      {obfs !== '' && (
        <FormField
          name={['settings', 'obfsHost']}
          label={t('pages.xray.snell.obfsHost')}
          tooltip={t('pages.xray.snell.obfsHostHint')}
        >
          <Input placeholder="bing.com" />
        </FormField>
      )}

      <FormField
        name={['settings', 'udp']}
        label={t('pages.xray.snell.udp')}
        tooltip={t('pages.xray.snell.udpHint')}
        valueProp="checked"
      >
        <Switch />
      </FormField>
    </>
  );
}
