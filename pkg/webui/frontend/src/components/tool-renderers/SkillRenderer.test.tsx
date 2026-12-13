import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import SkillRenderer from './SkillRenderer';

it('shows the lowercase skill name, loaded status and full directory', () => {
  const directory = '/home/user/very/long/path/to/kodelet/skills/test-skill';
  const metadata = { skillName: 'Very-Long-Skill-Name-For-Testing', directory };
  render(<SkillRenderer toolResult={{ toolName: 'skill', success: true, metadata }} />);

  expect(screen.getByText('very-long-skill-name-for-testing')).toBeInTheDocument();
  expect(screen.getByText('loaded')).toBeInTheDocument();
  expect(screen.getByText(directory)).toBeInTheDocument();
});
