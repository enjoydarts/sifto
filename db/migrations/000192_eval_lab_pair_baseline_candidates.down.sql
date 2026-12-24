DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM eval_production_pair_baselines) THEN
    RAISE EXCEPTION 'cannot roll back pair baseline lifecycle while candidate or review history exists';
  END IF;
END $$;
DROP TABLE IF EXISTS eval_production_pair_baselines;
