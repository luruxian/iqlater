// 职责: 登录页左侧的品牌示意，用一条示例请求展示 IQLater 的「识别任务 → 应用策略 → 路由」流程。
// 关联文件:
//   frontend/src/features/auth/components/two-column-auth.tsx
//   frontend/src/features/auth/sign-in/login-styles.css
//   frontend/src/locales/en/base.json
//   frontend/src/locales/zh-CN/base.json
// 注意事项:
//   步骤依次点亮的动画只在页面加载时播放一次，prefers-reduced-motion 下由 login-styles.css 关闭。

import { useTranslation } from 'react-i18next';

const STEPS = ['classify', 'policy', 'route'] as const;

export default function RoutingPreview() {
  const { t } = useTranslation();

  return (
    <figure className='routing-preview rounded-[12px] border border-[#cfd9c2] bg-[#e9eddf] p-6'>
      <figcaption className='text-[13px] text-[#536943]'>{t('auth.brand.route.caption')}</figcaption>
      <p className='mt-2 text-[17px] leading-snug font-semibold tracking-[-0.02em]'>“{t('auth.brand.route.request')}”</p>

      <ol className='mt-6 grid grid-cols-3 gap-3'>
        {STEPS.map((step, index) => (
          <li key={step} className='route-step relative' style={{ '--step': index } as React.CSSProperties}>
            <div className='flex items-center'>
              <span className='route-dot relative z-10 size-3 shrink-0 rounded-full border-2 border-[#8a9c74] bg-[#e9eddf]' />
              {index < STEPS.length - 1 ? <span className='route-line ml-1 h-px flex-1 bg-[#bfcbb0]' /> : null}
            </div>
            <p className='mt-3 text-[12px] text-[#5f714b]'>{t(`auth.brand.route.${step}.label`)}</p>
            <p className='route-value mt-0.5 text-[13px] leading-snug font-semibold'>{t(`auth.brand.route.${step}.value`)}</p>
          </li>
        ))}
      </ol>
    </figure>
  );
}
