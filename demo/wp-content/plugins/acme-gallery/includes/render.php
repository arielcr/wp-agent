<?php
/**
 * Gallery markup.
 *
 * @package Acme_Gallery
 */

defined( 'ABSPATH' ) || exit;

/**
 * Renders the [acme_gallery] shortcode: the images that the ids attribute
 * lists, or the ones attached to the page, in a grid.
 *
 * @param array|string $atts Shortcode attributes.
 * @return string
 */
function acme_gallery_shortcode( $atts ) {
	$atts = shortcode_atts(
		array(
			'ids'     => '',
			'columns' => 3,
			'size'    => 'medium',
		),
		$atts,
		'acme_gallery'
	);

	if ( '' !== $atts['ids'] ) {
		$ids = wp_parse_id_list( $atts['ids'] );
	} else {
		$ids = wp_list_pluck( get_attached_media( 'image' ), 'ID' );
	}

	$settings = get_option( 'acme_gallery_settings', array() );
	$style    = sprintf(
		'--acme-gallery-columns:%d;--acme-gallery-max-width:%dpx',
		absint( $atts['columns'] ),
		absint( $settings['width'] )
	);

	$html = '<div class="acme-gallery" style="' . esc_attr( $style ) . '">';
	foreach ( $ids as $id ) {
		$html .= '<figure class="acme-gallery__item">' . wp_get_attachment_image( $id, $atts['size'] );
		if ( ! empty( $settings['captions'] ) ) {
			$html .= '<figcaption>' . esc_html( wp_get_attachment_caption( $id ) ) . '</figcaption>';
		}
		$html .= '</figure>';
	}
	$html .= '</div>';

	return $html;
}
