/**
 * Who each avatar sounds like: one of ChatGPT's voices, which Codex uses, and one of the OpenAI
 * API's. OpenAI doesn't say which are male or female, so these follow reviews and its samples.
 */
export const voices = {
  'bow-tie': ['arbor', 'ballad'], // the British men
  brooch: ['vale', 'shimmer'], // a British woman; a low, soothing one
  glasses: ['cove', 'cedar'],
  bob: ['sol', 'marin'],
  moustache: ['spruce', 'ash'], // calm; a little hoarse
  braid: ['maple', 'coral'],
  cap: ['ember', 'verse'],
  earrings: ['juniper', 'sage'],
};

/** The avatar's voice, or undefined for the server's default if it offers neither. */
export const voiceFor = (avatar, offered) =>
  voices[avatar]?.find((voice) => offered?.includes(voice));
