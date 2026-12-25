export type Repeat = '' | 'day' | 'weekday' | 'week' | 'month' | 'year';
export type CalendarEvent = {
  id: string; revision: number; title: string; all_day: boolean; start: string; end: string; time_zone?: string;
  repeat: Repeat; repeat_until: string; repository: string; place: string; notes: string;
  created_by: { id: string; name: string }; can_edit: boolean;
};
export type Occurrence = { event: CalendarEvent; occurrence: string; start_at?: string; end_at?: string; start?: string; end?: string };
