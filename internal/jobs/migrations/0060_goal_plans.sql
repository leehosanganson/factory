-- Keep the planning marker even when the goal is deleted or the ticket detached.
ALTER TABLE factory_threads ADD COLUMN plan_goal TEXT;
CREATE INDEX factory_plans ON factory_threads(plan_goal) WHERE plan_goal IS NOT NULL;
