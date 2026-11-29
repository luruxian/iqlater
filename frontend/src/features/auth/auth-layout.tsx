import { appPath } from '@/lib/app-path';
import { LanguageSwitch } from '@/components/language-switch';
import './sign-in/login-styles.css';

interface Props {
  children: React.ReactNode;
}

export default function AuthLayout({ children }: Props) {
  return (
    <div className='auth-shell bg-background text-foreground relative min-h-screen antialiased'>
      <header className='absolute top-0 right-0 left-0 z-50 flex h-24 items-center justify-end px-6 sm:px-10 lg:justify-between lg:px-14'>
        <a href='https://iqlater.com/' className='auth-focus hidden rounded-sm lg:block'>
          <img src={appPath('/iqlater-logo.png')} alt='IQLater' className='h-14 w-auto' />
        </a>
        <LanguageSwitch />
      </header>

      <main className='relative z-10 min-h-screen'>{children}</main>
    </div>
  );
}
