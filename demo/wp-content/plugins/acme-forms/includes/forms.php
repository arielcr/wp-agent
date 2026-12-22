<?php
/**
 * Saved forms.
 *
 * @package Acme_Forms
 */

defined( 'ABSPATH' ) || exit;

/**
 * Returns a saved form, or null when no form has that ID.
 *
 * @param int $id Form ID.
 * @return array|null
 */
function acme_forms_get_form( $id ) {
	$forms = get_option( 'acme_forms_forms', array() );

	return isset( $forms[ $id ] ) ? $forms[ $id ] : null;
}
