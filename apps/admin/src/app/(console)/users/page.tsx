import { routePage } from '@/components/records/RoutePage';

const page = routePage('users');

export const generateMetadata = page.generateMetadata;
export default page.Page;
