-- MiMate v0.14.2: Allow device_profile in vault.account_credentials check constraint.

ALTER TABLE vault.account_credentials
    DROP CONSTRAINT IF EXISTS account_credentials_field_name_check;

ALTER TABLE vault.account_credentials
    ADD CONSTRAINT account_credentials_field_name_check
    CHECK (field_name IN (
        'pass_token',
        'service_token',
        'xiaomi_user_id',
        'c_user_id',
        'mobile_id',
        'device_profile',
        'ssecurity',
        'ph',
        'slh'
    ));
