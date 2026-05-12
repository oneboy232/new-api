import React from 'react';
import { Card } from '@douyinfe/semi-ui';
import { Bell } from 'lucide-react';
import { marked } from 'marked';

const NoticeCard = ({ noticeContent, CARD_PROPS, t }) => {
  if (!noticeContent) return null;

  const htmlContent = marked.parse(noticeContent);

  return (
    <Card
      {...CARD_PROPS}
      className='shadow-sm !rounded-2xl lg:col-span-4'
      title={
        <div className='flex items-center gap-2'>
          <Bell size={16} />
          {t('公告')}
        </div>
      }
      bodyStyle={{ padding: 0 }}
    >
      <div className='px-4 py-3'>
        <div
          dangerouslySetInnerHTML={{ __html: htmlContent }}
          className='notice-content'
        />
      </div>
    </Card>
  );
};

export default NoticeCard;
