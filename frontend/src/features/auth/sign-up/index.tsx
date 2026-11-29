import { Link } from '@tanstack/react-router';
import { useTranslation } from 'react-i18next';
import { appPath } from '@/lib/app-path';
import AuthLayout from '../auth-layout';
import TwoColumnAuth from '../components/two-column-auth';
import { SignUpForm } from './components/sign-up-form';

export default function SignUp() {
  const { t } = useTranslation();

  return (
    <AuthLayout>
      <TwoColumnAuth
        title={t('users.invitation.registrationTitle')}
        description={
          <>
            {t('users.invitation.registrationDescription')}{' '}
            <Link to='/sign-in' className='text-foreground hover:text-primary font-medium underline underline-offset-4'>
              {t('users.invitation.signIn')}
            </Link>
          </>
        }
        rightFooter={
          <p className='text-muted-foreground text-sm leading-relaxed'>
            {t('users.invitation.termsPrefix')}{' '}
            <a href={appPath('/terms')} className='text-foreground hover:text-primary font-medium underline underline-offset-4'>
              {t('users.invitation.terms')}
            </a>{' '}
            {t('users.invitation.termsAnd')}{' '}
            <a href={appPath('/privacy')} className='text-foreground hover:text-primary font-medium underline underline-offset-4'>
              {t('users.invitation.privacy')}
            </a>
            .
          </p>
        }
        rightMaxWidthClassName='max-w-xl'
      >
        <SignUpForm />
      </TwoColumnAuth>
    </AuthLayout>
  );
}
