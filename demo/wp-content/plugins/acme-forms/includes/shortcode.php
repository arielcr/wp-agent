<?php
/**
 * The [acme_form] shortcode.
 *
 * @package Acme_Forms
 */

defined( 'ABSPATH' ) || exit;

add_shortcode( 'acme_form', 'acme_forms_shortcode' );

/**
 * Renders the form that the id attribute names.
 *
 * @param array|string $atts Shortcode attributes.
 * @return string Form markup, or nothing when there is no such form.
 */
function acme_forms_shortcode( $atts ) {
	$atts = shortcode_atts( array( 'id' => 0 ), $atts, 'acme_form' );
	$form = acme_forms_get_form( (int) $atts['id'] );

	if ( null === $form ) {
		return '';
	}

	return acme_forms_render( $form );
}
