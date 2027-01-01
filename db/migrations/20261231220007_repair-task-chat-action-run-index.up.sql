-- Keep this version for existing databases. The replacement index migrations
-- build a valid index before they drop this one concurrently.
SELECT 1;
