import { IQLaterWordmark } from '@/components/iqlater-logo';
import { LanguageSwitch } from '@/components/language-switch';
import './sign-in/login-styles.css';

interface Props {
  children: React.ReactNode;
}

export default function AuthLayout({ children }: Props) {
  return (
    <div className='auth-shell relative min-h-screen bg-[#f6f5f0] text-[#242b27] antialiased'
      style={{ fontFamily: 'Manrope, Arial, "PingFang SC", "Microsoft YaHei", sans-serif' }}
    >
      <header className='absolute top-0 right-0 left-0 z-50 flex h-20 items-center justify-between px-6 sm:px-10 lg:px-14'>
        <a href='https://iqlater.com/' className='auth-focus rounded-sm' aria-label='IQLater'>
          <IQLaterWordmark className='text-[26px]' />
        </a>
        <div className='text-[#242b27] [&_button:hover]:bg-[#e9eddf]'>
          <LanguageSwitch />
        </div>
      </header>

      <main className='relative z-10 min-h-screen'>{children}</main>
    </div>
  );
}
