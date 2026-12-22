<?php
/**
 * Form markup.
 *
 * @package Acme_Forms
 */

defined( 'ABSPATH' ) || exit;

/**
 * Returns the markup of a form: its title, its fields, a spam trap and the
 * submit button. Each type of field has its own renderer.
 *
 * @param array $form Form settings and fields.
 * @return string
 */
function acme_forms_render( $form ) {
	$form = wp_parse_args(
		$form,
		array(
			'id'     => 0,
			'title'  => '',
			'fields' => array(),
			'submit' => __( 'Send', 'acme-forms' ),
		)
	);

	$html  = '<form class="acme-form" method="post" action="' . esc_url( admin_url( 'admin-post.php' ) ) . '">';
	$html .= '<input type="hidden" name="action" value="acme_forms_submit">';
	$html .= '<input type="hidden" name="acme_form_id" value="' . absint( $form['id'] ) . '">';
	$html .= wp_nonce_field( 'acme_forms_submit_' . absint( $form['id'] ), '_acme_forms_nonce', true, false );

	if ( '' !== $form['title'] ) {
		$html .= '<h3 class="acme-form__title">' . esc_html( $form['title'] ) . '</h3>';
	}

	foreach ( $form['fields'] as $field ) {
		if ( empty( $field['type'] ) ) {
			continue;
		}

		$html .= acme_forms_render_field( $field );
	}

	// Bots fill in every field. People don't see this one.
	$html .= '<p class="acme-form__trap" aria-hidden="true"><input type="text" name="acme_website" tabindex="-1" autocomplete="off"></p>';
	$html .= '<p class="acme-form__submit"><button type="submit">' . esc_html( $form['submit'] ) . '</button></p>';
	$html .= '</form>';

	return $html;
}
