UPDATE connections
SET config = json_remove(config, '$.server_url')
WHERE type = 'scn'
  AND json_type(config, '$.server_url') IS NOT NULL;
