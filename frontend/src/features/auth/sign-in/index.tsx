import { useSearch } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import AuthLayout from '../auth-layout';
import TwoColumnAuth from '../components/two-column-auth';
import { UserAuthForm } from './components/user-auth-form';

export default function SignIn() {
  const { t } = useTranslation();
  const { redirect } = useSearch({ from: '/(auth)/sign-in' });

  return (
    <AuthLayout>
      <TwoColumnAuth
        title={t('auth.signIn.title')}
        description={t('auth.signIn.subtitle')}
        rightFooter={<p className='text-muted-foreground text-[13px] leading-relaxed'>{t('auth.signIn.footer.agreement')}</p>}
      >
        <UserAuthForm redirect={redirect} />
      </TwoColumnAuth>
    </AuthLayout>
  );
}
