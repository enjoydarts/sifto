DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM eval_detector_check_receipts) THEN
    RAISE EXCEPTION 'cannot drop eval_detector_check_receipts while audit receipts exist';
  END IF;
END $$;

DROP TABLE IF EXISTS eval_detector_check_receipts;
